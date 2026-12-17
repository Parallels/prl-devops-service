package fakeprlctl

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/Parallels/prl-devops-service/models"
)

// TestFixtureMatchesTheModel is the drift guard.
//
// vm_full.json is written the way prlctl prints, so if models.ParallelsVM
// loses a field, gains a field the fake never produces, or renames a tag, the
// key sets stop matching and this fails with the exact names involved. When
// real prlctl output is captured (the prlctl_real tier) new keys land here as
// the first thing to fix.
func TestFixtureMatchesTheModel(t *testing.T) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(CanonicalVMRaw(), &raw); err != nil {
		t.Fatalf("vm_full.json is not valid JSON: %v", err)
	}

	remarshalled, err := json.Marshal(CanonicalVM())
	if err != nil {
		t.Fatalf("the canonical VM does not re-marshal: %v", err)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(remarshalled, &out); err != nil {
		t.Fatal(err)
	}

	if missing := missingKeys(raw, out); len(missing) > 0 {
		t.Errorf("models.ParallelsVM drops keys prlctl prints: %s", strings.Join(missing, ", "))
	}
	for _, key := range missingKeys(out, raw) {
		if serviceOnlyKeys[key] {
			continue
		}
		t.Errorf("models.ParallelsVM emits keys the fixture never had: %s", key)
	}
}

// TestUnknownHardwareKeySurvivesRoundTrip covers the Extras path of
// Hardware.MarshalJSON/UnmarshalJSON: a device type the model does not know
// must come back byte-for-byte, because DevOps re-writes VM JSON in a few
// places and silently dropping a device would corrupt it.
func TestUnknownHardwareKeySurvivesRoundTrip(t *testing.T) {
	vm := CanonicalVM()

	if _, ok := vm.Hardware.Extras["tpm"]; !ok {
		t.Fatalf("the unknown hardware key was not preserved; extras are %v", keysOfRaw(vm.Hardware.Extras))
	}

	remarshalled, err := json.Marshal(vm.Hardware)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(remarshalled), `"tpm"`) {
		t.Fatalf("re-marshalled hardware dropped tpm: %s", remarshalled)
	}
	if !strings.Contains(string(remarshalled), `"v2"`) {
		t.Fatalf("re-marshalled hardware altered tpm: %s", remarshalled)
	}
	if !strings.Contains(string(remarshalled), `"serial0"`) {
		t.Fatalf("serial0 was dropped from hardware: %s", remarshalled)
	}
}

func keysOfRaw(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	return out
}

// TestHardwareMarshalIsDeterministic underpins the golden files: encoding/json
// sorts map keys, so a byte comparison is meaningful.
func TestHardwareMarshalIsDeterministic(t *testing.T) {
	vm := CanonicalVM()
	first, err := json.Marshal(vm.Hardware)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		again, err := json.Marshal(CanonicalVM().Hardware)
		if err != nil {
			t.Fatal(err)
		}
		if string(again) != string(first) {
			t.Fatalf("hardware marshalling is not deterministic:\n%s\n%s", first, again)
		}
	}
}

// TestDefaultInventoryCoversTheInterestingShapes guards the seeded inventory
// the suites depend on: losing one of these shapes quietly turns off a whole
// area of coverage.
func TestDefaultInventoryCoversTheInterestingShapes(t *testing.T) {
	records := DefaultVMs()
	if len(records) != 3 {
		t.Fatalf("default inventory has %d VMs, want 3", len(records))
	}

	byName := map[string]bool{}
	for _, record := range records {
		byName[record.VM.Name] = true
	}
	for _, wanted := range []string{"devops-it-ubuntu", "devops-it-macos", "devops-it-windows"} {
		if !byName[wanted] {
			t.Fatalf("default inventory is missing %q", wanted)
		}
	}

	ubuntu, mac := records[0].VM, records[1].VM
	if ubuntu.InternalIpAddress == "" {
		t.Error("the linux guest must ship with an address, otherwise the IP paths are never exercised")
	}
	if ubuntu.Home == "" {
		t.Error("the canonical record needs a Home so the patch engine has something to restore")
	}
	if !models.IsMacVM(mac) {
		t.Errorf("devops-it-macos is not a Mac VM (%q/%q); models.IsMacVM would ignore it", mac.Type, mac.OS)
	}
	if mac.InternalIpAddress != "" {
		t.Error("the macOS guest must start without an address so the IP poke worker has a job")
	}
	if mac.State != "stopped" {
		t.Errorf("the macOS guest is %q; capacity tests need it stopped", mac.State)
	}
	if len(records[2].Snapshots) != 2 {
		t.Errorf("the paused guest needs a snapshot tree, got %d entries", len(records[2].Snapshots))
	}
	for _, record := range records {
		if !strings.HasPrefix(record.VM.Name, "devops-it-") {
			t.Errorf("VM %q is outside the devops-it- prefix; write-enabled runs refuse anything else", record.VM.Name)
		}
	}
}

// serviceOnlyKeys are keys models.ParallelsVM carries that prlctl never
// prints. "user" is stamped by the service after the fetch (which account the
// VM was listed under) and has no omitempty, so it always re-appears.
var serviceOnlyKeys = map[string]bool{"user": true}

func missingKeys(from, into map[string]json.RawMessage) []string {
	missing := []string{}
	for key := range from {
		if _, ok := into[key]; !ok {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	return missing
}
