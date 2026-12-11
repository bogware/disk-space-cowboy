package health

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const scanJSON = `{"devices":[{"name":"/dev/nvme0","type":"nvme"},{"name":"/dev/sda","type":"sat"}]}`

const nvmeJSON = `{"smartctl":{"exit_status":0},"device":{"name":"/dev/nvme0","protocol":"NVMe"},
"model_name":"Example NVMe 1TB","serial_number":"SN123","nvme_total_capacity":1000204886016,
"smart_status":{"passed":true},"temperature":{"current":41},"power_on_time":{"hours":1234},
"nvme_smart_health_information_log":{"critical_warning":0,"percentage_used":3,"media_errors":0}}`

const ataJSON = `{"smartctl":{"exit_status":64},"device":{"name":"/dev/sda","protocol":"ATA"},
"model_name":"Example HDD 4TB","user_capacity":{"bytes":4000787030016},"rotation_rate":5400,
"smart_status":{"passed":true},"ata_smart_attributes":{"table":[
{"id":5,"name":"Reallocated_Sector_Ct","value":100,"thresh":10,"raw":{"value":8}},
{"id":197,"name":"Current_Pending_Sector","value":100,"thresh":0,"raw":{"value":0}}]}}`

func fakeRunner(t *testing.T) Runner {
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		joined := name + " " + strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "--scan-open"):
			return []byte(scanJSON), nil
		case strings.HasSuffix(joined, "/dev/nvme0"):
			return []byte(nvmeJSON), nil
		case strings.HasSuffix(joined, "/dev/sda"):
			return []byte(ataJSON), errors.New("exit status 64")
		}
		t.Fatalf("unexpected command %q", joined)
		return nil, nil
	}
}

func TestSmartctlParsing(t *testing.T) {
	rep, err := check(context.Background(), func(string) (string, error) { return "smartctl", nil }, fakeRunner(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Disks) != 2 {
		t.Fatalf("disks = %+v", rep.Disks)
	}
	nv := rep.Disks[0]
	if nv.Type != "nvme" || nv.Status != StatusOK || *nv.TemperatureC != 41 || *nv.WearPercentUsed != 3 {
		t.Fatalf("nvme = %+v", nv)
	}
	hdd := rep.Disks[1]
	if hdd.Type != "hdd" || hdd.Status != StatusWarning || *hdd.ReallocatedSectors != 8 {
		t.Fatalf("hdd = %+v", hdd)
	}
}

func TestNoSmartctlGivesAdvice(t *testing.T) {
	rep, _ := check(context.Background(), func(string) (string, error) { return "", errors.New("nope") },
		func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("unavailable") })
	if rep == nil || len(rep.Advice) == 0 || !strings.Contains(rep.Advice[0], "smartmontools") {
		t.Fatalf("report = %+v", rep)
	}
}
