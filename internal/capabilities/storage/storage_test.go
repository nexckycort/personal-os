package storage

import (
	"testing"

	"github.com/nexckycort/personal-os/internal/protocol"
)

const lsblkJSON = `{"blockdevices":[
 {"name":"zram0","path":"/dev/zram0","type":"disk","size":33101447168,"model":null,"serial":null,"fstype":"swap","label":null,"uuid":null,"mountpoints":["[SWAP]"],"rm":false,"ro":false,"tran":null},
 {"name":"nvme0n1","path":"/dev/nvme0n1","type":"disk","size":1000204886016,"model":"KINGSTON SNV3S1000G","serial":"X1","fstype":null,"label":null,"uuid":null,"mountpoints":[null],"rm":false,"ro":false,"tran":"nvme",
  "children":[
   {"name":"nvme0n1p1","path":"/dev/nvme0n1p1","type":"part","size":4294967296,"model":null,"serial":null,"fstype":"vfat","label":null,"uuid":"AB","mountpoints":["/boot"],"rm":"0","ro":false,"tran":"nvme"},
   {"name":"nvme0n1p2","path":"/dev/nvme0n1p2","type":"part","size":995909902336,"model":null,"serial":null,"fstype":"btrfs","label":null,"uuid":"CD","mountpoints":["/home","/"],"rm":false,"ro":false,"tran":"nvme"}
  ]}]}`

func TestParseLsblk(t *testing.T) {
	ds, err := ParseLsblk([]byte(lsblkJSON))
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 4 || ds[1].Model != "KINGSTON SNV3S1000G" || len(ds[1].Mountpoints) != 0 {
		t.Fatalf("%+v", ds)
	}
	if ds[2].Parent != "nvme0n1" || ds[2].Depth != 1 || ds[3].Mountpoints[1] != "/" || ds[2].Size != 4294967296 {
		t.Fatalf("%+v", ds[2:])
	}
	if _, err := ParseLsblk([]byte("not json")); err == nil {
		t.Fatal("expected error")
	}
}

func TestParseMountinfo(t *testing.T) {
	in := "24 1 0:22 /@ / rw,noatime shared:1 - btrfs /dev/nvme0n1p2 rw,ssd\n" +
		"25 24 0:5 / /proc rw - proc proc rw\n" +
		"26 24 0:23 /@home /home/my\\040dir rw - btrfs /dev/nvme0n1p2 rw\n" +
		"27 24 259:1 / /boot rw - vfat /dev/nvme0n1p1 rw\n"
	ms := ParseMountinfo([]byte(in))
	if len(ms) != 4 || ms[2].MountPoint != "/home/my dir" || ms[0].FSType != "btrfs" || ms[0].Source != "/dev/nvme0n1p2" {
		t.Fatalf("%+v", ms)
	}
	if IsPhysical(ms[1]) || !IsPhysical(ms[0]) || !IsPhysical(ms[3]) {
		t.Fatal("IsPhysical")
	}
	us := FSUsage([]Mount{{MountPoint: "/", Source: "/dev/x", FSType: "ext4"}, {MountPoint: "/", Source: "/dev/x", FSType: "ext4"}})
	if len(us) != 1 || len(us[0].Also) != 1 || us[0].Total == 0 {
		t.Fatalf("dedupe: %+v", us)
	}
}

func TestParseSmartctl(t *testing.T) {
	ok := ParseSmartctl("/dev/nvme0n1", []byte(`{"model_name":"KINGSTON","smart_status":{"passed":true},"temperature":{"current":41},"power_on_time":{"hours":1234},"nvme_smart_health_information_log":{"percentage_used":3}}`))
	if ok.Error != nil || !*ok.Passed || *ok.TemperatureC != 41 || *ok.PowerOnHours != 1234 || *ok.PercentUsed != 3 {
		t.Fatalf("%+v", ok)
	}
	denied := ParseSmartctl("/dev/nvme0n1", []byte(`{"smartctl":{"exit_status":2,"messages":[{"string":"Smartctl open device: /dev/nvme0n1 failed: Permission denied","severity":"error"}]}}`))
	if denied.Error == nil || denied.Error.Code != protocol.CodePrivilegeRequired {
		t.Fatalf("%+v", denied)
	}
	bad := HealthInput{Device: "/etc/../dev/sda"}
	if bad.Validate() == nil {
		t.Fatal("traversal accepted")
	}
	if args := SmartctlArgs("/dev/sda"); args[len(args)-2] != "--" {
		t.Fatalf("device must follow --: %v", args)
	}
}
