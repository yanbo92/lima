//go:build darwin && !no_vz

// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package vz

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/Code-Hex/vz/v3"
	"github.com/docker/go-units"
	"github.com/sirupsen/logrus"

	"github.com/lima-vm/lima/v2/pkg/sshutil"
)

// Pressure or an invalid sample returns the full allocation on the first poll.
// Shrink only after 30 seconds of headroom, leaving a dead band for cache churn.
type balloonPolicy struct {
	targetMiB int
	healthy   int
}

func (p *balloonPolicy) update(availableKiB uint64, actualMiB int) {
	switch {
	case availableKiB < 352*1024:
		*p = balloonPolicy{}
	case actualMiB < p.targetMiB:
		// Respect guest reclaim. Lower the VZ request as well, so a later
		// refill changes the device target even if we were at the cap.
		*p = balloonPolicy{targetMiB: actualMiB}
	case availableKiB < 512*1024 || p.targetMiB >= 384:
		p.healthy = 0
	default:
		p.healthy++
		if p.healthy == 10 {
			p.targetMiB = min(p.targetMiB+64, 384)
			p.healthy = 0
		}
	}
}

// Use the existing SSH control connection. Older Linux guests need neither
// PSI nor a new guest agent. Zero is the fail-open value for the policy.
func balloonSample(ctx context.Context, ssh sshutil.SSHExe, config, host string, total uint64) (uint64, int) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	const sample = `getconf PAGESIZE && awk '
		$1 == "MemAvailable:" { print $2, $3 }
		$1 == "balloon_inflate" { up = $2 }
		$1 == "balloon_deflate" { down = $2 }
		END { print up, down }
	' /proc/meminfo /proc/vmstat`
	cmd := exec.CommandContext(ctx, ssh.Exe, append(ssh.Args, "-o", "BatchMode=yes", "-F", config, host, sample)...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	fields := strings.Fields(string(out))
	if err != nil || len(fields) != 5 || fields[2] != "kB" {
		return 0, 0
	}
	page, errPage := strconv.ParseUint(fields[0], 10, 64)
	available, errMem := strconv.ParseUint(fields[1], 10, 64)
	up, errUp := strconv.ParseUint(fields[3], 10, 64)
	down, errDown := strconv.ParseUint(fields[4], 10, 64)
	if errPage != nil || errMem != nil || errUp != nil || errDown != nil ||
		page < 4096 || page > 65536 || page&(page-1) != 0 ||
		available > total/1024 || down > up || up-down > total/page {
		return 0, 0
	}
	// Round down so reconciliation cannot take memory back from the guest.
	return available, int((up - down) * page / units.MiB)
}

func (l *LimaVzDriver) runBalloon(ctx context.Context) {
	inst := l.Instance
	size, err := units.RAMInBytes(*inst.Config.Memory)
	if err != nil || size < 2*units.GiB {
		logrus.Warn("VZ memory balloon requires at least 2 GiB")
		return
	}
	ssh, err := sshutil.NewSSHExe()
	if err != nil {
		logrus.WithError(err).Warn("VZ memory balloon disabled")
		return
	}
	devices := l.machine.MemoryBalloonDevices()
	if len(devices) == 0 {
		return
	}
	device, ok := devices[0].(*vz.VirtioTraditionalMemoryBalloonDevice)
	if !ok {
		return
	}
	var policy balloonPolicy
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if l.machine.State() != vz.VirtualMachineStateRunning {
				return
			}
			available, actual := balloonSample(ctx, ssh, inst.SSHConfigFile, inst.Hostname, uint64(size))
			prev := policy.targetMiB
			policy.update(available, actual)
			if prev != policy.targetMiB && ctx.Err() == nil && l.machine.State() == vz.VirtualMachineStateRunning {
				target := size - int64(policy.targetMiB)*units.MiB
				device.SetTargetVirtualMachineMemorySize(uint64(target))
				logrus.Infof("VZ balloon: target %d MiB, available %d KiB, prior balloon %d MiB", target/units.MiB, available, actual)
			}
		}
	}
}
