// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"strconv"

	"github.com/foundriesio/composeapp/pkg/compose"
	"github.com/foundriesio/fioup/pkg/api"
	"github.com/spf13/cobra"
)

type (
	diffOptions struct {
		commonOptions
		toVersion   int
		fromVersion int
		blobs       bool
	}
)

func init() {
	opts := &diffOptions{}
	cmd := &cobra.Command{
		Use:   "diff [<to-version> [<from-version>]]",
		Short: "Show differences between two versions",
		Long: `Show differences between two versions

Calculates the difference in size and blob count between two versions.
The latest available and the current versions are used if <to-version> and <from-version> are not specified respectively.`,
		Run: func(cmd *cobra.Command, args []string) {
			var err error
			if len(args) > 1 {
				opts.fromVersion, err = strconv.Atoi(args[1])
				DieNotNil(err, "invalid from-version number specified")
			} else {
				opts.fromVersion = -1 // current version is implied if not specified
			}
			if len(args) > 0 {
				opts.toVersion, err = strconv.Atoi(args[0])
				DieNotNil(err, "invalid to-version number specified")
			} else {
				opts.toVersion = -1 // the latest available version is implied if not specified
			}
			doDiff(cmd, opts)
		},
		Args: cobra.RangeArgs(0, 2),
	}
	addCommonOptions(cmd, &opts.commonOptions)
	cmd.Flags().BoolVarP(&opts.blobs, "blobs", "b", false, "Show diff blob details")
	rootCmd.AddCommand(cmd)
}

func doDiff(cmd *cobra.Command, opts *diffOptions) {
	diff, err := api.Diff(cmd.Context(), config, opts.fromVersion, opts.toVersion, api.WithTUFEnabled(opts.enableTuf))
	if errors.Is(err, fs.ErrNotExist) {
		DieNotNil(fmt.Errorf("cannot calucate diff because targets metadata is not available locally; " +
			"please run the 'check' command to obtain the metadata and try again"))
	}
	DieNotNil(err, "failed to obtain diff:")
	if diff.FromTarget.IsUnknown() {
		fmt.Println("Failed to get current target: diff computed assuming no update is installed")
	}
	fmt.Printf("Update size from version %d to %d:\n", diff.FromTarget.Version, diff.ToTarget.Version)
	fmt.Printf("  On wire size: %s\n", compose.FormatBytesInt64(diff.WireSize))
	fmt.Printf("  On disk size: %s\n", compose.FormatBytesInt64(diff.DiskSize))
	fmt.Printf("  Blob count:   %d\n", diff.BlobCount())
	if change := osChange(*diff.FromTarget, *diff.ToTarget); change != "" {
		// The sizes above are the apps'.
		fmt.Printf("  OS update:    %s (not in the sizes above)\n", change)
	}
	if opts.blobs {
		fmt.Println("  Blobs:")
		for baseURL, b := range diff.Blobs {
			fmt.Println("  - " + baseURL)
			for _, b := range b {
				fmt.Printf("\t- %s: on wire %9s, on disk %s\n", b.Descriptor.Digest,
					compose.FormatBytesInt64(b.Descriptor.Size),
					compose.FormatBytesInt64(b.StoreSize+b.RuntimeSize))
			}
		}
	}
}
