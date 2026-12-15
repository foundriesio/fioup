// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package main

import (
	"fmt"
	"strconv"

	"github.com/foundriesio/composeapp/pkg/update"
	"github.com/foundriesio/fioup/pkg/api"
	"github.com/spf13/cobra"
)

type (
	fetchOptions struct {
		version int
		workers int
	}
)

func init() {
	opts := fetchOptions{
		version: -1,
		workers: defaultFetchWorkers,
	}

	cmd := &cobra.Command{
		Use:   "fetch [<version>]",
		Short: "Initialize and fetch update or resume interrupted one",
		Run: func(cmd *cobra.Command, args []string) {
			if len(args) > 0 {
				var err error
				opts.version, err = strconv.Atoi(args[0])
				if err != nil {
					cobra.CheckErr(fmt.Errorf("invalid version number: %w", err))
				}
			}
			validateWorkers(opts.workers)
			doFetch(cmd, &opts)
		},
		Args: cobra.RangeArgs(0, 1),
		Annotations: map[string]string{
			lockFlagKey: "true",
		},
	}
	addWorkersFlag(cmd, &opts.workers)
	rootCmd.AddCommand(cmd)
}

func doFetch(cmd *cobra.Command, opts *fetchOptions) {
	DieNotNil(api.Fetch(cmd.Context(), config, opts.version,
		append(updateHandlers,
			api.WithFetchProgressHandler(update.GetFetchProgressPrinter(update.WithIndentation(8))),
			api.WithOSFetchProgressHandler(osProgressPrinter(8)),
			api.WithFetchWorkers(opts.workers),
		)...,
	))
}
