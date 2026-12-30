// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package ostree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/foundriesio/fioup/pkg/config"
)

// DefaultOS is the OS name when neither pacman.os nor a deployment names one.
const DefaultOS = "lmp"

// osName returns pacman.os, else the booted deployment's OS, else the first
// deployment's, else DefaultOS.
func (s *sysroot) osName(deployments []Deployment) string {
	if s.os != "" {
		return s.os
	}
	for _, d := range deployments {
		if d.Booted {
			return d.OS
		}
	}
	if len(deployments) > 0 {
		return deployments[0].OS
	}
	return DefaultOS
}

// Deploy deploys the commit to boot next. ostree keeps the kernel arguments
// of the merge deployment, and merges its /etc.
func (s *sysroot) Deploy(ctx context.Context, hash string) error {
	if !hashRe.MatchString(hash) {
		return fmt.Errorf("invalid commit hash %q", hash)
	}
	deployments, err := s.Deployments(ctx)
	if err != nil {
		return err
	}
	if err := s.pinTestBooted(deployments); err != nil {
		return err
	}
	return runOSTree(ctx, s.adminArgs("deploy", "--os="+s.osName(deployments), hash)...)
}

// pinTestBooted writes the booted commit to fioup-booted in test mode, if it
// is not there yet. Without it, the first deployment counts as booted, and
// after a deploy that is the new one: it would look booted with no reboot.
func (s *sysroot) pinTestBooted(deployments []Deployment) error {
	if !s.testMode || s.testBootedHash() != "" {
		return nil
	}
	for _, d := range deployments {
		if d.Booted {
			return os.WriteFile(filepath.Join(s.path, BootedHashFile), []byte(d.Hash+"\n"), 0o644)
		}
	}
	return nil
}

// Undeploy removes the deployments of the commit that are not booted; it does
// nothing if there are none.
func (s *sysroot) Undeploy(ctx context.Context, hash string) error {
	// Each pass removes one deployment; a few passes cover any sysroot.
	for range 8 {
		deployments, err := s.Deployments(ctx)
		if err != nil {
			return err
		}
		index := -1
		for _, d := range deployments {
			if d.Hash == hash && !d.Booted {
				index = d.Index
				break
			}
		}
		if index < 0 {
			return nil
		}
		if err := runOSTree(ctx, s.adminArgs("undeploy", strconv.Itoa(index))...); err != nil {
			return err
		}
	}
	return fmt.Errorf("commit %s is still deployed after undeploying it", hash)
}

// DeploymentDir returns the directory of the commit's first deployment.
func (s *sysroot) DeploymentDir(ctx context.Context, hash string) (string, error) {
	deployments, err := s.Deployments(ctx)
	if err != nil {
		return "", err
	}
	for _, d := range deployments {
		if d.Hash == hash {
			return filepath.Join(s.path, "ostree", "deploy", d.OS, "deploy",
				fmt.Sprintf("%s.%d", d.Hash, d.Serial)), nil
		}
	}
	return "", fmt.Errorf("commit %s is not deployed", hash)
}

// adminArgs returns the arguments of an `ostree admin` command on the sysroot.
func (s *sysroot) adminArgs(cmd string, args ...string) []string {
	res := []string{"admin", cmd}
	if s.path != "" && s.path != config.DefaultSysroot {
		res = append(res, "--sysroot="+s.path)
	}
	return append(res, args...)
}
