// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/foundriesio/composeapp/pkg/update"
	fioconfig "github.com/foundriesio/fioconfig/app"
	"github.com/foundriesio/fioup/internal/events"
	"github.com/foundriesio/fioup/pkg/api"
	"github.com/foundriesio/fioup/pkg/client"
	cfg "github.com/foundriesio/fioup/pkg/config"
	"github.com/foundriesio/fioup/pkg/state"
	"github.com/spf13/cobra"
)

type (
	daemonOpts struct {
		configEnabled bool
		fioconfig     fioconfigOpts
		workers       int
	}

	updater struct {
		opts daemonOpts

		gw        *client.GatewayClient
		sender    *events.EventSender
		configApp *fioconfig.App

		sleepInterval time.Duration
		// rebootTried is set once the daemon ran the reboot command.
		rebootTried bool
	}
)

func init() {
	opts := daemonOpts{workers: defaultFetchWorkers}
	cmd := &cobra.Command{
		Use:   "daemon",
		Short: "Start the update agent daemon",
		Run: func(cmd *cobra.Command, args []string) {
			validateWorkers(opts.workers)
			doDaemon(cmd, opts)
		},
		Args: cobra.NoArgs,
		Annotations: map[string]string{
			lockFlagKey: "true",
		},
	}
	cmd.Flags().BoolVar(&opts.configEnabled, "fioconfig", true, "Include fioconfig daemon logic.")
	addWorkersFlag(cmd, &opts.workers)
	opts.fioconfig.ApplyToCmd(cmd)
	rootCmd.AddCommand(cmd)
}

func NewUpdater(opts daemonOpts) *updater {
	u := updater{
		opts: opts,
	}
	u.reload(false)
	return &u
}

func (u *updater) reload(reloadConfig bool) {
	var err error

	u.Close()

	if reloadConfig {
		config, err = cfg.NewConfig(configPaths)
		DieNotNil(err)
	}

	u.gw, err = client.NewGatewayClient(config, nil, "")
	DieNotNil(err, "Failed to create gateway client")

	u.sender, err = events.NewEventSender(config, u.gw)
	DieNotNil(err, "Failed to create event sender")
	u.sender.Start()

	if u.opts.configEnabled {
		u.opts.fioconfig.AssertCanExtract()
		u.configApp, err = fioconfig.NewAppWithConfig(
			config.TomlConfig(),
			u.opts.fioconfig.secretsDir,
			u.opts.fioconfig.unsafeHandlers,
		)
		DieNotNil(err, "Failed to create fioconfig client")
	}

	pollingSecStr := config.TomlConfig().GetDefault("uptane.polling_seconds", "300")
	pollingSec, err := strconv.Atoi(pollingSecStr)
	if err != nil || pollingSec <= 0 {
		pollingSec = 300
		slog.Warn("Invalid value for uptane.polling_seconds. Using default value", "value", pollingSecStr, "default", pollingSec)
	}

	u.sleepInterval = time.Duration(time.Duration(pollingSec) * time.Second)
}

func doDaemon(cmd *cobra.Command, opts daemonOpts) {
	slog.Info("Daemon starting", "pid", os.Getpid())
	ctx, cancel := signal.NotifyContext(cmd.Context(), os.Interrupt)
	defer cancel()

	sigHUP := make(chan os.Signal, 1)
	signal.Notify(sigHUP, syscall.SIGHUP)

	updater := NewUpdater(opts)
	defer updater.Close()

	for {
		updater.checkConfig(ctx, sigHUP)

		nowait, err := updater.checkUpdates(ctx)
		updater.checkForCI(err)
		if nowait {
			continue
		}

		if reloadConfig := updater.sleep(ctx, sigHUP, updater.sleepInterval); reloadConfig {
			updater.reload(true)
		}
	}
}

// checkForCI looks to see if we are doing e2e testing and will exit the
// the daemon.
func (u *updater) checkForCI(err error) {
	if os.Getenv("FIOUP_E2E_RUNONCE") == "1" {
		slog.Info("e2e running, exiting daemon")
		u.Close()
		DieNotNil(err)
		os.Exit(0)
	}
}

// reboot runs the reboot command once per daemon run. If there is none, or
// it fails, the daemon keeps reporting and checking its config, and no
// update runs until the device reboots.
func (u *updater) reboot() {
	if u.rebootTried {
		return
	}
	u.rebootTried = true
	command := config.GetRebootCommand()
	if command == "" {
		slog.Info("No reboot command is set; reboot the device to finish the OS update")
		return
	}
	// Report the deploy before the device goes down.
	if err := events.FlushEvents(config.GetDBPath(), u.gw); err != nil {
		slog.Warn("failed to send events before the reboot", "error", err)
	}
	slog.Info("Rebooting to finish the OS update", "command", command)
	if out, err := runRebootCommand(command); err != nil {
		slog.Error("The reboot command failed; reboot the device to finish the OS update",
			"command", command, "error", err, "output", strings.TrimSpace(string(out)))
	}
}

// runRebootCommand runs the reboot command; tests replace it, so that they
// never reboot the machine they run on.
var runRebootCommand = func(command string) ([]byte, error) {
	return exec.Command("/bin/sh", "-c", command).CombinedOutput()
}

func (u *updater) Close() {
	if u.sender != nil {
		u.sender.Stop()
	}
}

func (u *updater) sleep(ctx context.Context, sigHUP chan os.Signal, sleepInterval time.Duration) (reloadConfig bool) {
	if sleepInterval > time.Second*5 {
		slog.Info("Waiting before next check...", "interval", sleepInterval)
	}
	select {
	case <-ctx.Done():
		slog.Debug("Received SIGINT, exiting")
		u.Close()
		os.Exit(0)
	case <-sigHUP:
		slog.Info("Received SIGHUP")
		reloadConfig = true
	case <-time.After(sleepInterval):
	}
	return
}

func (u *updater) checkConfig(ctx context.Context, sigHUP chan os.Signal) {
	if u.opts.configEnabled {
		if configMayHaveChanged, _ := configCheck(&u.opts.fioconfig, u.configApp); configMayHaveChanged {
			// We need to see if we were given a SIGHUP and need to reload
			// our configuration, set sleep interval to 1 to give time to catch
			// signal but not long enough to noticeably block execution
			if reloadConfig := u.sleep(ctx, sigHUP, time.Second*1); reloadConfig {
				slog.Info("Reloading configuration")
				u.reload(true)
			}
		}
	}
}

func (u *updater) checkUpdates(ctx context.Context) (nowait bool, err error) {
	err = api.Update(ctx, config, -1,
		api.WithGatewayClient(u.gw),
		api.WithEventSender(u.sender),
		api.WithRequireLatest(true),
		api.WithMaxAttempts(3),
		api.WithPreStateHandler(preStateHandler),
		api.WithPostStateHandler(postStateHandler),
		api.WithFetchProgressHandler(update.GetFetchProgressPrinter(update.WithIndentation(8))),
		api.WithOSFetchProgressHandler(osProgressPrinter(8)),
		api.WithInstallProgressHandler(update.GetInstallProgressPrinter(update.WithIndentation(8))),
		api.WithStartProgressHandler(appStartHandler),
		api.WithFetchWorkers(u.opts.workers))
	if err != nil && errors.Is(err, state.ErrNewerVersionIsAvailable) {
		slog.Info("Cancelling current update, going to start a new one for the newer version")
		_, err := api.Cancel(ctx, config)
		if err != nil {
			slog.Error("Error canceling old update", "error", err)
		} else {
			// If cancelation was successful, proceed without waiting
			nowait = true
		}
	} else if err != nil && (errors.Is(err, state.ErrRebootRequired) || errors.Is(err, state.ErrBootFwUpdatePending)) {
		// Not an error, but kept: an e2e run-once exits with its code.
		slog.Info("Waiting for a reboot to finish the OS update", "reason", err)
		u.reboot()
	} else if err != nil && errors.Is(err, state.ErrOSRolledBack) {
		slog.Warn("The OS update rolled back; syncing the current target", "error", err)
		nowait = true
	} else if err != nil && errors.Is(err, state.ErrStartFailed) {
		slog.Info("Error starting updated target", "error", err)
		// Retry installation, or do a sync update, without waiting
		nowait = true
	} else if err != nil && !errors.Is(err, state.ErrCheckNoUpdate) {
		slog.Error("Error during update", "error", err)
	}
	return
}
