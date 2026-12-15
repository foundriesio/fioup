// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package ostree

import (
	"bufio"
	"bytes"
	"fmt"
	"regexp"
	"strconv"
)

// deploymentLineRe matches a deployment line of `ostree admin status`:
//
//	<'*' if booted, else ' '> <os> <commit>.<serial>[ (<state>)]
//
// where state is pending, rollback, staged or "finalization locked". The
// indented lines under it (Version, origin refspec, ...) are skipped.
var deploymentLineRe = regexp.MustCompile(`^([* ]) (\S+) ([0-9a-f]{64})\.(\d+)(?: \(([^)]*)\))?$`)

// parseAdminStatus parses the output of `ostree admin status` into the
// sysroot's deployments, in boot order.
func parseAdminStatus(out []byte) ([]Deployment, error) {
	var deployments []Deployment
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if line == "No deployments." {
			return nil, nil
		}
		m := deploymentLineRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		serial, err := strconv.Atoi(m[4])
		if err != nil {
			return nil, fmt.Errorf("parse deployment serial in %q: %w", line, err)
		}
		deployments = append(deployments, Deployment{
			OS:     m[2],
			Hash:   m[3],
			Serial: serial,
			Index:  len(deployments),
			Booted: m[1] == "*",
		})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return deployments, nil
}
