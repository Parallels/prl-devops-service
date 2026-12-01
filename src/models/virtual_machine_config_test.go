package models

import (
	"strings"
	"testing"
)

// The v1 hotfix touched only the device group's accepted operations. Nothing
// that passed before may start failing; the two that were handled but
// rejected (connect) or validated but unhandled (remove) must now pass.
func TestVirtualMachineConfigOperationValidateDeviceGroup(t *testing.T) {
	cases := []struct {
		name      string
		op        *VirtualMachineConfigRequestOperation
		wantError string
	}{
		{name: "add passes", op: &VirtualMachineConfigRequestOperation{Group: "device", Operation: "add", Value: "hdd"}},
		{name: "set passes", op: &VirtualMachineConfigRequestOperation{Group: "device", Operation: "set", Value: "hdd1"}},
		{name: "remove passes", op: &VirtualMachineConfigRequestOperation{Group: "device", Operation: "remove", Value: "hdd1"}},
		{name: "connect now passes (handled since day one)", op: &VirtualMachineConfigRequestOperation{Group: "device", Operation: "connect", Value: "cdrom1"}},
		{name: "disconnect passes", op: &VirtualMachineConfigRequestOperation{Group: "device", Operation: "disconnect", Value: "cdrom1"}},
		{
			name:      "unknown operation still rejected",
			op:        &VirtualMachineConfigRequestOperation{Group: "device", Operation: "explode", Value: "hdd1"},
			wantError: "not supported",
		},
		{
			name:      "empty value rejected",
			op:        &VirtualMachineConfigRequestOperation{Group: "device", Operation: "remove", Value: ""},
			wantError: "Value cannot be empty",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.op.Validate()

			if tc.wantError == "" {
				if err != nil {
					t.Fatalf("expected pass, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantError)
			}
			if !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("expected error containing %q, got %q", tc.wantError, err.Error())
			}
		})
	}
}
