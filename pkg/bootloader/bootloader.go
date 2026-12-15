// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

// Package bootloader tells the bootloader about OS updates, so it can boot the
// new deployment, count failed boots and roll back.
package bootloader

type (
	// Bootloader is notified around an OS deploy and after a good boot.
	Bootloader interface {
		// UpdateNotify runs before a deploy.
		UpdateNotify() error
		// InstallNotify runs after a deploy, with the new deployment's
		// directory.
		InstallNotify(deployDir string) error
		// SetBootOK confirms that the current boot is good.
		SetBootOK() error
	}

	none struct{}
)

// None returns a bootloader that needs no notifications, such as one with no
// rollback support.
func None() Bootloader { return none{} }

func (none) UpdateNotify() error        { return nil }
func (none) InstallNotify(string) error { return nil }
func (none) SetBootOK() error           { return nil }
