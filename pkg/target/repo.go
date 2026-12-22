// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause

package target

type (
	Repo interface {
		LoadTargets(update bool) (Targets, int, error)
	}
)
