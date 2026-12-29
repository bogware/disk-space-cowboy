package health

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

func nativeDisks(ctx context.Context, run Runner) ([]Disk, error) {
	switch runtime.GOOS {
	case "windows":
		return windowsDisks(ctx, run)
	case "darwin":
		return macDisks(ctx, run)
	default:
		return linuxDisks()
	}
}

const psScript = `$ErrorActionPreference='SilentlyContinue';` +
	`Get-PhysicalDisk | ForEach-Object { $r = $_ | Get-StorageReliabilityCounter;` +
	`[pscustomobject]@{Name=$_.FriendlyName; Serial=$_.SerialNumber; Media=[string]$_.MediaType; Bus=[string]$_.BusType;` +
	`Size=[int64]$_.Size; Health=[string]$_.HealthStatus; Temp=$r.Temperature; Wear=$r.Wear; Hours=$r.PowerOnHours;` +
	`ReadErr=$r.ReadErrorsUncorrected;` +
	`Volumes=(($_ | Get-Disk | Get-Partition | Where-Object DriveLetter | ForEach-Object { [string]$_.DriveLetter + ':' }) -join ',')} } | ConvertTo-Json -Compress`

type winDisk struct {
	Name    string `json:"Name"`
	Serial  string `json:"Serial"`
	Media   string `json:"Media"`
	Bus     string `json:"Bus"`
	Size    int64  `json:"Size"`
	Health  string `json:"Health"`
	Temp    *int   `json:"Temp"`
	Wear    *int   `json:"Wear"`
	Hours   *int64 `json:"Hours"`
	ReadErr *int64 `json:"ReadErr"`
	Volumes string `json:"Volumes"`
}

func windowsDisks(ctx context.Context, run Runner) ([]Disk, error) {
	out, err := run(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", psScript)
	out = bytes.TrimSpace(out)
	if len(out) == 0 {
		return nil, err
	}
	var list []winDisk
	if out[0] == '[' {
		if err := json.Unmarshal(out, &list); err != nil {
			return nil, err
		}
	} else {
		var one winDisk
		if err := json.Unmarshal(out, &one); err != nil {
			return nil, err
		}
		list = []winDisk{one}
	}
	var disks []Disk
	for _, w := range list {
		d := Disk{Device: w.Name, Model: w.Name, Serial: strings.TrimSpace(w.Serial), Bus: w.Bus, Size: w.Size,
			Source: "windows-storage", Status: StatusUnknown}
		switch strings.ToLower(w.Media) {
		case "ssd":
			d.Type = "ssd"
		case "hdd":
			d.Type = "hdd"
		}
		if strings.EqualFold(w.Bus, "NVMe") {
			d.Type = "nvme"
		}
		switch strings.ToLower(w.Health) {
		case "healthy":
			d.Status = StatusOK
		case "warning":
			d.Status = StatusWarning
			d.Notes = append(d.Notes, "Windows reports this disk's health as Warning")
		case "unhealthy":
			d.Status = StatusFailing
			d.Notes = append(d.Notes, "Windows reports this disk as Unhealthy — back up now")
		}
		if w.Temp != nil && *w.Temp > 0 {
			d.TemperatureC = w.Temp
		}
		d.WearPercentUsed = w.Wear
		d.PowerOnHours = w.Hours
		d.MediaErrors = w.ReadErr
		for _, v := range strings.Split(w.Volumes, ",") {
			if v = strings.TrimSpace(v); v != "" {
				d.Volumes = append(d.Volumes, v)
			}
		}
		if d.TemperatureC == nil && d.PowerOnHours == nil {
			d.Notes = append(d.Notes, "detailed counters need an Administrator terminal")
		}
		grade(&d)
		disks = append(disks, d)
	}
	return disks, nil
}

var macDiskLine = regexp.MustCompile(`^(/dev/disk\d+) \(([^)]*)\):`)

func macDisks(ctx context.Context, run Runner) ([]Disk, error) {
	out, err := run(ctx, "diskutil", "list", "physical")
	if len(out) == 0 {
		return nil, err
	}
	var disks []Disk
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		m := macDiskLine.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		info, _ := run(ctx, "diskutil", "info", m[1])
		d := Disk{Device: m[1], Source: "diskutil", Status: StatusUnknown}
		isc := bufio.NewScanner(bytes.NewReader(info))
		for isc.Scan() {
			k, v, ok := strings.Cut(isc.Text(), ":")
			if !ok {
				continue
			}
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			switch k {
			case "Device / Media Name":
				d.Model = v
			case "Protocol":
				d.Bus = v
			case "Solid State":
				switch v {
				case "Yes":
					d.Type = "ssd"
				case "No":
					d.Type = "hdd"
				}
			case "SMART Status":
				switch {
				case strings.HasPrefix(v, "Verified"):
					d.Status = StatusOK
				case strings.HasPrefix(v, "Failing"):
					d.Status = StatusFailing
					d.Notes = append(d.Notes, "SMART status Failing — back up now")
				}
			case "Disk Size":
				if i := strings.Index(v, "("); i >= 0 {
					f := strings.Fields(v[i+1:])
					if len(f) > 0 {
						d.Size, _ = strconv.ParseInt(f[0], 10, 64)
					}
				}
			}
		}
		disks = append(disks, d)
	}
	return disks, nil
}

func linuxDisks() ([]Disk, error) {
	entries, err := os.ReadDir("/sys/block")
	if err != nil {
		return nil, err
	}
	var disks []Disk
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, "loop") || strings.HasPrefix(n, "ram") || strings.HasPrefix(n, "zram") ||
			strings.HasPrefix(n, "dm-") || strings.HasPrefix(n, "md") || strings.HasPrefix(n, "sr") {
			continue
		}
		base := filepath.Join("/sys/block", n)
		d := Disk{Device: "/dev/" + n, Source: "sysfs", Status: StatusUnknown}
		if b, err := os.ReadFile(filepath.Join(base, "size")); err == nil {
			sectors, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
			d.Size = sectors * 512
		}
		if d.Size == 0 {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(base, "device", "model")); err == nil {
			d.Model = strings.TrimSpace(string(b))
		}
		if strings.HasPrefix(n, "nvme") {
			d.Type = "nvme"
		} else if b, err := os.ReadFile(filepath.Join(base, "queue", "rotational")); err == nil {
			if strings.TrimSpace(string(b)) == "0" {
				d.Type = "ssd"
			} else {
				d.Type = "hdd"
			}
		}
		d.Notes = append(d.Notes, "no SMART data without smartctl")
		d.Volumes = linuxMounts(n)
		disks = append(disks, d)
	}
	return disks, nil
}

// linuxMounts lists where partitions of disk (e.g. sda, nvme0n1) are mounted.
func linuxMounts(disk string) []string {
	f, err := os.Open("/proc/mounts")
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 || !strings.HasPrefix(fields[0], "/dev/") {
			continue
		}
		if partOf(strings.TrimPrefix(fields[0], "/dev/"), disk) {
			out = append(out, strings.ReplaceAll(fields[1], `\040`, " "))
		}
	}
	return out
}

// partOf reports whether device dev (sda1, nvme0n1p2) is disk or one of its partitions.
func partOf(dev, disk string) bool {
	if dev == disk {
		return true
	}
	rest, ok := strings.CutPrefix(dev, disk)
	if !ok || rest == "" {
		return false
	}
	// Disks named with a trailing digit (nvme0n1, mmcblk0) number their
	// partitions after a "p"; nvme0n10 is another namespace, not a partition.
	if last := disk[len(disk)-1]; last >= '0' && last <= '9' {
		if rest, ok = strings.CutPrefix(rest, "p"); !ok {
			return false
		}
	}
	_, err := strconv.Atoi(rest)
	return err == nil
}
