// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package bootloader

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// fakeEnv stands in for the environment tools: no test runs a real one.
type fakeEnv struct {
	vars    map[string]string
	sets    []string
	envs    []string
	failSet bool
}

func (f *fakeEnv) run(env []string, name string, args ...string) (string, error) {
	f.envs = append(f.envs, strings.Join(env, " "))
	switch {
	case strings.HasSuffix(name, "_setenv"):
		if f.failSet {
			return "", errors.New("set failed")
		}
		f.sets = append(f.sets, args[0]+"="+args[1])
		f.vars[args[0]] = args[1]
		return "", nil
	case strings.HasSuffix(name, "_printenv"):
		name := args[len(args)-1]
		v, ok := f.vars[name]
		if !ok {
			return "", errors.New(name + " not defined")
		}
		return v + "\n", nil
	}
	return "", errors.New("unexpected command " + name)
}

func newFake(t *testing.T, mode string, block bool, vars map[string]string) (Bootloader, *fakeEnv) {
	t.Helper()
	if vars == nil {
		vars = map[string]string{}
	}
	f := &fakeEnv{vars: vars}
	return New(Options{Mode: mode, UpdateBlock: block, Run: f.run}), f
}

func TestModes(t *testing.T) {
	for _, mode := range []string{"", ModeNone, "unknown"} {
		require.Equal(t, None(), New(Options{Mode: mode}), mode)
	}

	b, f := newFake(t, ModeUbootGeneric, true, nil)
	require.NoError(t, b.UpdateNotify())
	require.Equal(t, []string{"bootcount=0", "rollback=0"}, f.sets)
	f.vars["bootcount"] = "2"
	require.NoError(t, b.SetBootOK())
	require.Equal(t, []string{"bootcount=0", "rollback=0", "bootcount=0"}, f.sets)
	require.False(t, b.BootFwUpdatePending(), "uboot_generic has no boot firmware updates")

	for _, mode := range []string{ModeUbootMasked, ModeFioVB, ModeFioEFI} {
		b, f := newFake(t, mode, true, map[string]string{"bootcount": "3"})
		require.NoError(t, b.UpdateNotify(), mode)
		require.Equal(t, []string{"bootcount=0", "upgrade_available=1", "rollback=0"}, f.sets, mode)
		f.sets = nil
		f.vars["bootcount"] = "1"
		require.NoError(t, b.SetBootOK(), mode)
		require.Equal(t, []string{"bootcount=0", "upgrade_available=0"}, f.sets, mode)

		// A good boot again writes nothing.
		f.sets = nil
		require.NoError(t, b.SetBootOK(), mode)
		require.Empty(t, f.sets, mode)
	}
}

func TestSetFailure(t *testing.T) {
	b, f := newFake(t, ModeUbootMasked, true, nil)
	f.failSet = true
	require.Error(t, b.UpdateNotify())
	require.Error(t, b.SetBootOK())
}

func writeVersion(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if content != "" {
		p := filepath.Join(dir, VersionFile)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
	return dir
}

func TestInstallNotify(t *testing.T) {
	cases := []struct {
		name, mode, file, current string
		wantSet                   bool
	}{
		{"newer firmware", ModeUbootMasked, "bootfirmware_version=5\n", "4", true},
		{"same firmware", ModeUbootMasked, "bootfirmware_version=4\n", "4", false},
		{"unknown current", ModeFioVB, "bootfirmware_version=4\n", "", true},
		{"no version file", ModeUbootMasked, "", "4", false},
		{"malformed file", ModeUbootMasked, "version=5\n", "4", false},
		{"no firmware updates", ModeUbootGeneric, "bootfirmware_version=5\n", "4", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vars := map[string]string{}
			if tc.current != "" {
				vars[versionKey] = tc.current
			}
			b, f := newFake(t, tc.mode, true, vars)
			require.NoError(t, b.InstallNotify(writeVersion(t, tc.file)))
			require.Equal(t, tc.wantSet, f.vars["bootupgrade_available"] == "1")
			require.Equal(t, tc.wantSet, b.BootFwUpdatePending())
		})
	}

	t.Run("fioefi gets the deployment", func(t *testing.T) {
		b, f := newFake(t, ModeFioEFI, true, map[string]string{versionKey: "1"})
		dir := writeVersion(t, "bootfirmware_version=2\n")
		require.NoError(t, b.InstallNotify(dir))
		require.Equal(t, "1", f.vars["bootupgrade_available"])
		for _, env := range f.envs {
			require.Equal(t, TargetSysrootEnv+"="+dir, env)
		}
	})
}

func TestVerifyDeploy(t *testing.T) {
	version := func(content string) func() ([]byte, error) {
		return func() ([]byte, error) {
			if content == "" {
				return nil, fs.ErrNotExist
			}
			return []byte(content), nil
		}
	}
	cases := []struct {
		name    string
		mode    string
		block   bool
		vars    map[string]string
		target  string
		wantErr error
	}{
		{"no firmware updates", ModeUbootGeneric, true, map[string]string{"bootupgrade_available": "1"}, "", nil},
		{"update pending, blocked", ModeUbootMasked, true, map[string]string{"bootupgrade_available": "1"}, "",
			ErrBootFwUpdatePending},
		{"update pending, not blocked", ModeUbootMasked, false, map[string]string{"bootupgrade_available": "1"}, "",
			nil},
		{"protection off", ModeUbootMasked, true, map[string]string{versionKey: "5"}, "bootfirmware_version=1", nil},
		{"older firmware", ModeFioVB, true, map[string]string{"rollback_protection": "1", versionKey: "5"},
			"bootfirmware_version=4\n", ErrBootFwRejected},
		{"same firmware", ModeFioVB, true, map[string]string{"rollback_protection": "1", versionKey: "5"},
			"bootfirmware_version=5\n", nil},
		{"newer firmware", ModeFioVB, true, map[string]string{"rollback_protection": "1", versionKey: "5"},
			"bootfirmware_version=6\n", nil},
		{"no version file", ModeFioVB, true, map[string]string{"rollback_protection": "1", versionKey: "5"}, "", nil},
		{"malformed file", ModeFioVB, true, map[string]string{"rollback_protection": "1", versionKey: "5"},
			"version=6\n", ErrBootFwRejected},
		{"not a number", ModeFioVB, true, map[string]string{"rollback_protection": "1", versionKey: "5"},
			"bootfirmware_version=v6\n", ErrBootFwRejected},
		{"unknown current", ModeFioVB, true, map[string]string{"rollback_protection": "1"},
			"bootfirmware_version=0\n", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, f := newFake(t, tc.mode, tc.block, tc.vars)
			err := b.VerifyDeploy(version(tc.target))
			if tc.wantErr == nil {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, tc.wantErr)
			}
			require.Empty(t, f.sets, "verifying changes nothing")
		})
	}
}

func TestParseVersion(t *testing.T) {
	for in, want := range map[string]string{
		"bootfirmware_version=12\n":          "12",
		"bootfirmware_version=12\nother=1\n": "12",
		"  bootfirmware_version = 7 \n":      "7",
		"# header\nbootfirmware_version=3\n": "3",
	} {
		got, err := parseVersion([]byte(in))
		require.NoError(t, err, in)
		require.Equal(t, want, got, in)
	}
	_, err := parseVersion([]byte("firmware=1"))
	require.Error(t, err)
}
