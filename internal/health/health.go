// Package health reports physical disk health. It prefers smartctl (from
// smartmontools) and falls back to what the OS exposes natively.
package health

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Status values.
const (
	StatusOK      = "ok"
	StatusWarning = "warning"
	StatusFailing = "failing"
	StatusUnknown = "unknown"
)

// Disk is one physical disk's health summary.
type Disk struct {
	Device             string   `json:"device"`
	Model              string   `json:"model,omitempty"`
	Serial             string   `json:"serial,omitempty"`
	Type               string   `json:"type,omitempty"` // ssd, hdd, nvme
	Bus                string   `json:"bus,omitempty"`
	Size               int64    `json:"size,omitempty"`
	Status             string   `json:"status"`
	Source             string   `json:"source"`
	TemperatureC       *int     `json:"temperature_c,omitempty"`
	PowerOnHours       *int64   `json:"power_on_hours,omitempty"`
	WearPercentUsed    *int     `json:"wear_percent_used,omitempty"`
	ReallocatedSectors *int64   `json:"reallocated_sectors,omitempty"`
	PendingSectors     *int64   `json:"pending_sectors,omitempty"`
	MediaErrors        *int64   `json:"media_errors,omitempty"`
	Notes              []string `json:"notes,omitempty"`
	// Volumes on the disk (drive letters or mount points), when known.
	Volumes []string `json:"volumes,omitempty"`
	// Score (0-100), Grade (A-F) and the Reasons for them, set by Rate.
	Score   int      `json:"score,omitempty"`
	Grade   string   `json:"grade,omitempty"`
	Reasons []Reason `json:"reasons,omitempty"`
}

// Report is the full health report.
type Report struct {
	Disks             []Disk   `json:"disks"`
	SmartctlAvailable bool     `json:"smartctl_available"`
	Advice            []string `json:"advice,omitempty"`
}

// Runner executes a command and returns stdout (also on non-zero exit, since
// smartctl encodes findings in its exit status).
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

func defaultRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.Bytes(), err
}

// Check gathers health for all physical disks.
func Check(ctx context.Context) (*Report, error) {
	return check(ctx, exec.LookPath, defaultRunner)
}

func check(ctx context.Context, lookPath func(string) (string, error), run Runner) (*Report, error) {
	rep := &Report{}
	if _, err := lookPath("smartctl"); err == nil {
		rep.SmartctlAvailable = true
		disks, denied, err := smartctlDisks(ctx, run)
		if err == nil && len(disks) > 0 {
			rep.Disks = disks
		}
		if denied {
			rep.Advice = append(rep.Advice, "Some disks could not be opened. Re-run elevated for full SMART data: "+elevatedHint())
		}
	} else {
		rep.Advice = append(rep.Advice, "Install smartmontools for full SMART data: "+installHint())
	}
	if len(rep.Disks) == 0 {
		disks, err := nativeDisks(ctx, run)
		if err != nil && len(rep.Advice) == 0 {
			return nil, err
		}
		rep.Disks = disks
	}
	if len(rep.Disks) == 0 {
		return rep, errors.New("no physical disks found")
	}
	return rep, nil
}

func installHint() string {
	switch runtime.GOOS {
	case "windows":
		return "winget install smartmontools.smartmontools"
	case "darwin":
		return "brew install smartmontools"
	default:
		return "sudo apt install smartmontools (or your distro's equivalent)"
	}
}

func elevatedHint() string {
	if runtime.GOOS == "windows" {
		return "open an Administrator terminal and run `dscowboy health`"
	}
	return "sudo dscowboy health"
}

// --- smartctl ---------------------------------------------------------------

type smartScan struct {
	Devices []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"devices"`
}

type smartDevice struct {
	Smartctl struct {
		ExitStatus int `json:"exit_status"`
		Messages   []struct {
			String   string `json:"string"`
			Severity string `json:"severity"`
		} `json:"messages"`
	} `json:"smartctl"`
	Device struct {
		Name     string `json:"name"`
		Protocol string `json:"protocol"`
	} `json:"device"`
	ModelName    string `json:"model_name"`
	SerialNumber string `json:"serial_number"`
	UserCapacity struct {
		Bytes int64 `json:"bytes"`
	} `json:"user_capacity"`
	NVMeTotalCapacity int64 `json:"nvme_total_capacity"`
	RotationRate      *int  `json:"rotation_rate"`
	SmartStatus       *struct {
		Passed bool `json:"passed"`
	} `json:"smart_status"`
	Temperature *struct {
		Current int `json:"current"`
	} `json:"temperature"`
	PowerOnTime *struct {
		Hours int64 `json:"hours"`
	} `json:"power_on_time"`
	NVMeLog *struct {
		CriticalWarning int   `json:"critical_warning"`
		PercentageUsed  int   `json:"percentage_used"`
		MediaErrors     int64 `json:"media_errors"`
	} `json:"nvme_smart_health_information_log"`
	ATAAttributes *struct {
		Table []struct {
			ID     int    `json:"id"`
			Name   string `json:"name"`
			Value  int    `json:"value"`
			Thresh int    `json:"thresh"`
			Raw    struct {
				Value int64 `json:"value"`
			} `json:"raw"`
		} `json:"table"`
	} `json:"ata_smart_attributes"`
}

func smartctlDisks(ctx context.Context, run Runner) ([]Disk, bool, error) {
	out, err := run(ctx, "smartctl", "--scan-open", "--json")
	if len(out) == 0 {
		return nil, false, fmt.Errorf("smartctl --scan-open: %v", err)
	}
	var sc smartScan
	if err := json.Unmarshal(out, &sc); err != nil {
		return nil, false, err
	}
	var disks []Disk
	denied := false
	for _, d := range sc.Devices {
		// -n standby: don't spin up a sleeping disk just to read it.
		args := []string{"-a", "--json", "-n", "standby,0"}
		if d.Type != "" {
			args = append(args, "-d", d.Type)
		}
		args = append(args, d.Name)
		raw, _ := run(ctx, "smartctl", args...)
		var sd smartDevice
		if len(raw) == 0 || json.Unmarshal(raw, &sd) != nil {
			continue
		}
		if sd.Smartctl.ExitStatus&0x2 != 0 { // device open failed
			denied = true
			continue
		}
		if sd.SmartStatus == nil && sd.ModelName == "" && sd.Smartctl.ExitStatus == 0 {
			disks = append(disks, Disk{Device: d.Name, Source: "smartctl", Status: StatusUnknown,
				Notes: []string{"asleep (standby); not woken up to check it"}})
			continue
		}
		dk := fromSmart(d.Name, sd)
		smartExitNotes(&dk, sd.Smartctl.ExitStatus)
		disks = append(disks, dk)
	}
	return disks, denied, nil
}

func fromSmart(name string, sd smartDevice) Disk {
	d := Disk{Device: name, Model: sd.ModelName, Serial: sd.SerialNumber, Source: "smartctl",
		Size: sd.UserCapacity.Bytes, Bus: sd.Device.Protocol, Status: StatusUnknown}
	if d.Size == 0 {
		d.Size = sd.NVMeTotalCapacity
	}
	switch {
	case strings.EqualFold(sd.Device.Protocol, "NVMe"):
		d.Type = "nvme"
	case sd.RotationRate != nil && *sd.RotationRate == 0:
		d.Type = "ssd"
	case sd.RotationRate != nil:
		d.Type = "hdd"
	}
	if sd.SmartStatus != nil {
		if sd.SmartStatus.Passed {
			d.Status = StatusOK
		} else {
			d.Status = StatusFailing
			d.Notes = append(d.Notes, "SMART overall health check FAILED — back up this disk now")
		}
	}
	if sd.Temperature != nil && sd.Temperature.Current > 0 {
		t := sd.Temperature.Current
		d.TemperatureC = &t
	}
	if sd.PowerOnTime != nil {
		h := sd.PowerOnTime.Hours
		d.PowerOnHours = &h
	}
	if n := sd.NVMeLog; n != nil {
		pu := n.PercentageUsed
		d.WearPercentUsed = &pu
		me := n.MediaErrors
		d.MediaErrors = &me
		if n.CriticalWarning != 0 {
			d.Notes = append(d.Notes, fmt.Sprintf("NVMe critical warning flags 0x%x", n.CriticalWarning))
		}
	}
	if a := sd.ATAAttributes; a != nil {
		for _, at := range a.Table {
			v := at.Raw.Value
			switch at.ID {
			case 5:
				d.ReallocatedSectors = &v
			case 197:
				d.PendingSectors = &v
			case 177, 231, 233: // SSD wear indicators (normalized value counts down from 100)
				if d.WearPercentUsed == nil && at.Value > 0 && at.Value <= 100 {
					w := 100 - at.Value
					d.WearPercentUsed = &w
				}
			}
			if at.Thresh > 0 && at.Value <= at.Thresh {
				d.Notes = append(d.Notes, fmt.Sprintf("attribute %d (%s) at or below threshold", at.ID, at.Name))
			}
		}
	}
	grade(&d)
	return d
}

// smartExitNotes reads the findings smartctl reports only in its exit status.
func smartExitNotes(d *Disk, status int) {
	warn := func(msg string) {
		d.Notes = append(d.Notes, msg)
		if d.Status != StatusFailing {
			d.Status = StatusWarning
		}
	}
	if status&0x10 != 0 {
		warn("a pre-failure attribute is at or below its threshold")
	}
	if status&0x20 != 0 {
		warn("an attribute was at or below its threshold in the past")
	}
	if status&0x40 != 0 {
		warn("the drive's error log has errors")
	}
	if status&0x80 != 0 {
		warn("the drive's self-test log reports errors")
	}
}

// grade downgrades status based on warning signs.
func grade(d *Disk) {
	warn := func(msg string) {
		d.Notes = append(d.Notes, msg)
		if d.Status != StatusFailing {
			d.Status = StatusWarning
		}
	}
	if d.ReallocatedSectors != nil && *d.ReallocatedSectors > 0 {
		warn(fmt.Sprintf("%d reallocated sectors", *d.ReallocatedSectors))
	}
	if d.PendingSectors != nil && *d.PendingSectors > 0 {
		warn(fmt.Sprintf("%d sectors pending reallocation", *d.PendingSectors))
	}
	if d.MediaErrors != nil && *d.MediaErrors > 0 {
		warn(fmt.Sprintf("%d media errors", *d.MediaErrors))
	}
	if d.WearPercentUsed != nil && *d.WearPercentUsed >= 90 {
		warn(fmt.Sprintf("%d%% of rated endurance used", *d.WearPercentUsed))
	}
	if d.TemperatureC != nil && *d.TemperatureC >= 70 {
		warn(fmt.Sprintf("running hot (%d°C)", *d.TemperatureC))
	}
	for _, n := range d.Notes {
		if strings.Contains(n, "threshold") && d.Status == StatusOK {
			d.Status = StatusWarning
		}
	}
}
