// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

// Package bootloader tells the bootloader about OS updates, so it can boot the
// new deployment, count failed boots and roll back. It follows aklite: the
// same rollback modes, environment variables and boot firmware rules.
package bootloader

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/foundriesio/fioup/pkg/config"
)

type (
	// Bootloader is notified around an OS deploy and after a good boot.
	Bootloader interface {
		// UpdateNotify runs before a deploy.
		UpdateNotify() error
		// InstallNotify runs after a deploy, with the new deployment's
		// directory. It asks for a boot firmware update if the deployment
		// carries a different boot firmware version.
		InstallNotify(deployDir string) error
		// SetBootOK confirms that the current boot is good.
		SetBootOK() error
		// BootFwUpdatePending reports whether a boot firmware update waits for
		// a reboot to be confirmed.
		BootFwUpdatePending() bool
		// VerifyDeploy checks, before an OS deploy, that it may go on. It
		// returns ErrBootFwUpdatePending while a boot firmware update waits
		// for a reboot, if deploys are blocked then, and ErrBootFwRejected
		// when rollback protection refuses the target's boot firmware.
		// targetVersion reads the target's VersionFile.
		VerifyDeploy(targetVersion func() ([]byte, error)) error
	}

	// RunFunc runs an environment tool and returns its standard output. env
	// is added to the process environment.
	RunFunc func(env []string, name string, args ...string) (string, error)

	// Options configure a bootloader.
	Options struct {
		// Mode is the rollback mode: none, uboot_generic, uboot_masked,
		// fiovb or fioefi.
		Mode string
		// UpdateBlock blocks OS deploys while a boot firmware update waits
		// for a reboot.
		UpdateBlock bool
		// Run runs the environment tools; nil runs them for real.
		Run RunFunc
	}

	mode struct {
		setCmd, getCmd []string
		// masked modes also flag the update with upgrade_available.
		masked bool
		// bootFw modes support boot firmware updates and rollback
		// protection.
		bootFw bool
		// efi passes the deployment to the tools in TargetSysrootEnv.
		efi bool
	}

	envBootloader struct {
		mode
		updateBlock bool
		run         RunFunc
	}

	none struct{}
)

const (
	ModeNone         = "none"
	ModeUbootGeneric = "uboot_generic"
	ModeUbootMasked  = "uboot_masked"
	ModeFioVB        = "fiovb"
	ModeFioEFI       = "fioefi"

	// VersionFile holds the boot firmware version of a deployment, as
	// bootfirmware_version=<number>.
	VersionFile = "/usr/lib/firmware/version.txt"
	// TargetSysrootEnv tells the fioefi tools which deployment to read the
	// boot firmware from.
	TargetSysrootEnv = "FIO_OSTREE_TARGET_SYSROOT"

	versionKey = "bootfirmware_version"
)

var (
	ErrBootFwUpdatePending = errors.New("a boot firmware update waits for a reboot")
	ErrBootFwRejected      = errors.New("boot firmware rejected")

	modes = map[string]mode{
		ModeUbootGeneric: {setCmd: []string{"fw_setenv"}, getCmd: []string{"fw_printenv", "-n"}},
		ModeUbootMasked: {setCmd: []string{"fw_setenv"}, getCmd: []string{"fw_printenv", "-n"},
			masked: true, bootFw: true},
		ModeFioVB: {setCmd: []string{"fiovb_setenv"}, getCmd: []string{"fiovb_printenv"},
			masked: true, bootFw: true},
		ModeFioEFI: {setCmd: []string{"fioefi_setenv"}, getCmd: []string{"fioefi_printenv"},
			masked: true, bootFw: true, efi: true},
	}
)

// None returns a bootloader that needs no notifications, such as one with no
// rollback support.
func None() Bootloader { return none{} }

func (none) UpdateNotify() error                       { return nil }
func (none) InstallNotify(string) error                { return nil }
func (none) SetBootOK() error                          { return nil }
func (none) BootFwUpdatePending() bool                 { return false }
func (none) VerifyDeploy(func() ([]byte, error)) error { return nil }

// New returns the bootloader of a rollback mode. As in aklite, an unknown
// mode means none.
func New(opts Options) Bootloader {
	if opts.Mode == "" || opts.Mode == ModeNone {
		return None()
	}
	m, ok := modes[opts.Mode]
	if !ok {
		slog.Warn("unknown bootloader rollback mode, using none", "mode", opts.Mode)
		return None()
	}
	run := opts.Run
	if run == nil {
		run = runTool
	}
	return &envBootloader{mode: m, updateBlock: opts.UpdateBlock, run: run}
}

func runTool(env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), env...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err,
			strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

func (b *envBootloader) UpdateNotify() error {
	vars := [][2]string{{"bootcount", "0"}}
	if b.masked {
		vars = append(vars, [2]string{"upgrade_available", "1"})
	}
	vars = append(vars, [2]string{"rollback", "0"})
	return b.setVars(nil, vars...)
}

func (b *envBootloader) SetBootOK() error {
	vars := [][2]string{{"bootcount", "0"}}
	if b.masked {
		vars = append(vars, [2]string{"upgrade_available", "0"})
	}
	return b.setVars(nil, vars...)
}

func (b *envBootloader) InstallNotify(deployDir string) error {
	if !b.bootFw {
		return nil
	}
	var env []string
	if b.efi {
		env = []string{TargetSysrootEnv + "=" + deployDir}
	}
	data, err := os.ReadFile(filepath.Join(deployDir, VersionFile))
	if err != nil {
		slog.Warn("no boot firmware version in the deployment; skipping the boot firmware update", "error", err)
		return nil
	}
	target, err := parseVersion(data)
	if err != nil {
		slog.Warn("skipping the boot firmware update", "error", err)
		return nil
	}
	current, err := b.get(env, versionKey)
	if err == nil && current == target {
		slog.Info("The boot firmware is up to date", "version", current)
		return nil
	}
	if err != nil {
		slog.Warn("failed to get the current boot firmware version", "error", err)
		current = "unknown"
	}
	if err := b.setVars(env, [2]string{"bootupgrade_available", "1"}); err != nil {
		return fmt.Errorf("failed to request the boot firmware update: %w", err)
	}
	slog.Info("The boot firmware will be updated", "from", current, "to", target)
	return nil
}

func (b *envBootloader) BootFwUpdatePending() bool {
	if !b.bootFw {
		return false
	}
	v, err := b.get(nil, "bootupgrade_available")
	if err != nil {
		slog.Error("failed to get bootupgrade_available, assuming no boot firmware update", "error", err)
		return false
	}
	return v == "1"
}

func (b *envBootloader) VerifyDeploy(targetVersion func() ([]byte, error)) error {
	if !b.bootFw {
		return nil
	}
	if b.updateBlock && b.BootFwUpdatePending() {
		return ErrBootFwUpdatePending
	}
	if v, err := b.get(nil, "rollback_protection"); err != nil || v != "1" {
		return nil
	}
	data, err := targetVersion()
	if err != nil {
		slog.Info("no boot firmware version in the target, assuming no boot firmware update", "error", err)
		return nil
	}
	target, err := parseVersion(data)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBootFwRejected, err)
	}
	targetNum, err := strconv.ParseUint(target, 10, 64)
	if err != nil {
		return fmt.Errorf("%w: invalid boot firmware version %q", ErrBootFwRejected, target)
	}
	var currentNum uint64
	if current, err := b.get(nil, versionKey); err != nil {
		slog.Warn("failed to get the current boot firmware version, assuming 0", "error", err)
	} else if currentNum, err = strconv.ParseUint(current, 10, 64); err != nil {
		slog.Warn("invalid current boot firmware version, assuming 0", "version", current)
		currentNum = 0
	}
	if targetNum < currentNum {
		return fmt.Errorf("%w: rollback protection: version %d is older than the current %d",
			ErrBootFwRejected, targetNum, currentNum)
	}
	return nil
}

// setVars sets environment variables, skipping those that already have the
// value, to spare the flash that holds them.
func (b *envBootloader) setVars(env []string, vars ...[2]string) error {
	var errs []error
	for _, v := range vars {
		if cur, err := b.get(env, v[0]); err == nil && cur == v[1] {
			continue
		}
		args := append(append([]string{}, b.setCmd[1:]...), v[0], v[1])
		if _, err := b.run(env, b.setCmd[0], args...); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (b *envBootloader) get(env []string, name string) (string, error) {
	args := append(append([]string{}, b.getCmd[1:]...), name)
	out, err := b.run(env, b.getCmd[0], args...)
	return strings.TrimSpace(out), err
}

// parseVersion returns the value of the bootfirmware_version line.
func parseVersion(data []byte) (string, error) {
	_, after, found := strings.Cut(string(data), versionKey)
	if !found {
		return "", fmt.Errorf("no %s in %q", versionKey, strings.TrimSpace(string(data)))
	}
	after, _, _ = strings.Cut(after, "\n")
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(after), "=")), nil
}

// FromConfig returns the bootloader of bootloader.rollback_mode.
func FromConfig(cfg *config.Config) Bootloader {
	return New(Options{Mode: cfg.GetRollbackMode(), UpdateBlock: cfg.OSTreeUpdateBlock()})
}
