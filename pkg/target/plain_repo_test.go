// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

package target

import (
	"testing"

	"github.com/foundriesio/fioup/pkg/client"
)

const (
	testOSTreeHash = "c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00"
	testAppURI     = "hub.foundries.io/factory/app1@sha256:" +
		"1111111111111111111111111111111111111111111111111111111111111111"
)

func TestLoadTargetsOSTreeHash(t *testing.T) {
	targetsJSON := `{
	  "signed": {
	    "version": 3,
	    "targets": {
	      "intel-corei7-64-lmp-10": {
	        "hashes": {"sha256": "` + testOSTreeHash + `"},
	        "custom": {
	          "version": "10",
	          "targetFormat": "OSTREE",
	          "hardwareIds": ["intel-corei7-64"],
	          "docker_compose_apps": {"app1": {"uri": "` + testAppURI + `"}}
	        }
	      },
	      "intel-corei7-64-lmp-11": {
	        "hashes": {"sha256": "` + testOSTreeHash + `"},
	        "custom": {
	          "version": "11",
	          "hardwareIds": ["intel-corei7-64"]
	        }
	      },
	      "intel-corei7-64-lmp-12": {
	        "hashes": {"sha256": "` + client.EmptyOSTreeHash + `"},
	        "custom": {
	          "version": "12",
	          "targetFormat": "OSTREE",
	          "hardwareIds": ["intel-corei7-64"]
	        }
	      }
	    }
	  }
	}`
	r := &plainRepo{hardwareID: "intel-corei7-64"}
	if err := r.loadTargets([]byte(targetsJSON)); err != nil {
		t.Fatal(err)
	}
	targets := Targets(r.targets)
	ostreeTarget := targets.GetTargetByVersion(10)
	if ostreeTarget.OSTreeHash != testOSTreeHash {
		t.Errorf("OSTREE target hash = %q, want %q", ostreeTarget.OSTreeHash, testOSTreeHash)
	}
	if len(ostreeTarget.Apps) != 1 || ostreeTarget.Apps[0].URI != testAppURI {
		t.Errorf("OSTREE target apps = %+v", ostreeTarget.Apps)
	}
	if other := targets.GetTargetByVersion(11); other.IsUnknown() || other.OSTreeHash != "" {
		t.Errorf("target without targetFormat: %+v, want no OSTree hash", other)
	}
	// update-server gives an update without an OS the hash of empty input.
	if appsOnly := targets.GetTargetByVersion(12); appsOnly.IsUnknown() || appsOnly.OSTreeHash != "" {
		t.Errorf("target with the placeholder hash: %+v, want no OSTree hash", appsOnly)
	}
}

func TestTargetOSChanged(t *testing.T) {
	a := Target{ID: "a", Version: 1, OSTreeHash: testOSTreeHash}
	b := a
	if a.OSChanged(&b) || !a.Equals(&b) {
		t.Errorf("same OSTree hash: OSChanged=%v Equals=%v", a.OSChanged(&b), a.Equals(&b))
	}
	b.OSTreeHash = "other"
	if !a.OSChanged(&b) || a.Equals(&b) {
		t.Errorf("different OSTree hash: OSChanged=%v Equals=%v", a.OSChanged(&b), a.Equals(&b))
	}
}
