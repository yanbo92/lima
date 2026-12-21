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
	reclaimedMiB int
	healthy      int
}

func (p *balloonPolicy) update(availableKiB uint64) {
	switch {
	case availableKiB < 352*1024:
		*p = balloonPolicy{}
	case availableKiB < 512*1024 || p.reclaimedMiB >= 384:
		p.healthy = 0
	default:
		p.healthy++
		if p.healthy == 10 {
			p.reclaimedMiB += 64
			p.healthy = 0
		}
	}
}

// Use the existing SSH control connection. Older Linux guests need neither
// PSI nor a new guest agent. Zero is the fail-open value for the policy.
func availableKiB(ctx context.Context, ssh sshutil.SSHExe, config, host string, total uint64) uint64 {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ssh.Exe, append(ssh.Args, "-o", "BatchMode=yes", "-F", config, host,
		"awk '/^MemAvailable:/ {print $2, $3}' /proc/meminfo")...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	fields := strings.Fields(string(out))
	if err != nil || len(fields) != 2 || fields[1] != "kB" {
		return 0
	}
	n, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil || n > total/1024 {
		return 0
	}
	return n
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
			available := availableKiB(ctx, ssh, inst.SSHConfigFile, inst.Hostname, uint64(size))
			prev := policy.reclaimedMiB
			policy.update(available)
			if prev != policy.reclaimedMiB && ctx.Err() == nil && l.machine.State() == vz.VirtualMachineStateRunning {
				target := size - int64(policy.reclaimedMiB)*units.MiB
				device.SetTargetVirtualMachineMemorySize(uint64(target))
				logrus.Infof("VZ balloon: target %d MiB, available %d KiB", target/units.MiB, available)
			}
		}
	}
}
