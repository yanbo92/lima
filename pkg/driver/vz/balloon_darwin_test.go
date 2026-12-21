//go:build darwin && !no_vz

// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package vz

import (
	"testing"

	"gotest.tools/v3/assert"

	"github.com/lima-vm/lima/v2/pkg/sshutil"
)

func TestBalloonPolicy(t *testing.T) {
	var p balloonPolicy
	for _, tc := range []struct{ samples, mib, want int }{
		{9, 768, 0}, {1, 511, 0}, {9, 512, 0}, {1, 512, 64},
		{20, 768, 192}, {100, 768, 384}, {10, 352, 384},
		{1, 351, 0}, {9, 768, 0}, {1, 768, 64}, {1, 0, 0},
	} {
		for range tc.samples {
			p.update(uint64(tc.mib) * 1024)
		}
		assert.Equal(t, p.reclaimedMiB, tc.want, "%+v", tc)
	}
}

func TestBalloonSample(t *testing.T) {
	for _, tc := range []struct {
		script string
		want   uint64
	}{
		{"echo 786432 kB", 786432},
		{"echo 786432 MB", 0},
		{"echo 786432 kB extra", 0},
		{"echo -1 kB", 0},
		{"echo 2097153 kB", 0},
		{"echo 786432 kB; exit 1", 0},
		{"exec sleep 10", 0},
	} {
		ssh := sshutil.SSHExe{Exe: "/bin/sh", Args: []string{"-c", tc.script}}
		assert.Equal(t, availableKiB(t.Context(), ssh, "", "", 2<<30), tc.want, "%s", tc.script)
	}
}
