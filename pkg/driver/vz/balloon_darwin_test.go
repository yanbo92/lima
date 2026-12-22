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
			p.update(uint64(tc.mib)*1024, p.targetMiB)
		}
		assert.Equal(t, p.targetMiB, tc.want, "%+v", tc)
	}
}

func TestBalloonGuestDeflation(t *testing.T) {
	// The guest returned pages while the host still requested 384 MiB.
	p := balloonPolicy{targetMiB: 384}
	for _, tc := range []struct{ samples, actual, want int }{
		{1, 160, 160}, {9, 160, 160},
		{1, 109, 109}, {9, 109, 109},
		{1, 104, 104}, {9, 104, 104}, {1, 104, 168},
		{10, 168, 232}, {10, 232, 296}, {10, 296, 360},
		{10, 360, 384}, {10, 384, 384},
		{1, 0, 0}, {10, 0, 64},
	} {
		for range tc.samples {
			p.update(1190*1024, tc.actual)
		}
		assert.Equal(t, p.targetMiB, tc.want, "%+v", tc)
	}
	p.update(0, 0)
	assert.Equal(t, p, balloonPolicy{})
}

func TestBalloonSample(t *testing.T) {
	for _, tc := range []struct {
		script string
		want   uint64
		actual int
	}{
		{"echo 4096 1228800 kB 98304 71552", 1228800, 104},
		{"echo 16384 786432 kB 4096 0", 786432, 64},
		{"echo 65536 786432 kB 1024 0", 786432, 64},
		{"echo 4096 786432 kB 0 0", 786432, 0},
		{"echo 4096 786432 kB 10 11", 0, 0},
		{"echo 4096 786432 kB 10", 0, 0},
		{"echo 4096 786432 kB -1 0", 0, 0},
		{"echo 4096 786432 kB 18446744073709551615 0", 0, 0},
		{"echo 0 786432 kB 0 0", 0, 0},
		{"echo 4096 786432 MB 0 0", 0, 0},
		{"echo 4096 786432 kB 0 0 extra", 0, 0},
		{"echo 4096 -1 kB 0 0", 0, 0},
		{"echo 4096 2097153 kB 0 0", 0, 0},
		{"echo 4096 786432 kB 0 0; exit 1", 0, 0},
		{"exec sleep 10", 0, 0},
	} {
		ssh := sshutil.SSHExe{Exe: "/bin/sh", Args: []string{"-c", tc.script}}
		available, actual := balloonSample(t.Context(), ssh, "", "", 2<<30)
		assert.Equal(t, available, tc.want, "%s", tc.script)
		assert.Equal(t, actual, tc.actual, "%s", tc.script)
	}
}
