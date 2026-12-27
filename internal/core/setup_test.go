package core

import "testing"

func TestCLISetupRequiresConfirmationAndScope(t *testing.T) {
	invalid := [][]string{
		{}, {"pwsh"}, {"pwsh", "--path", `C:\PowerShell\pwsh.exe`},
		{"pwsh", "--yes"}, {"pwsh", "--path", "", "--yes"},
		{"pwsh", "--path", "pwsh.exe", "--extension-id", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--yes"},
		{"edge", "--extension-id", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		{"edge", "--extension-id", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "--yes"},
		{"edge", "--path", "junk", "--extension-id", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--yes"},
		{"remove-edge", "--extension-id", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--yes"},
		{"unknown", "--yes"},
	}
	for _, args := range invalid {
		if v, err := ParseSetup(args); err == nil {
			t.Fatalf("accepted invalid setup %q: %+v", args, v)
		}
	}
	valid := []struct {
		args   []string
		action string
	}{
		{[]string{"pwsh", "--path", `C:\Program Files\WindowsApps\Package\pwsh.exe`, "--yes"}, "setup-pwsh"},
		{[]string{"edge", "--extension-id", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "--yes"}, "setup-edge"},
		{[]string{"remove-edge", "--yes"}, "remove-edge"},
	}
	for _, x := range valid {
		r, err := ParseSetup(x.args)
		if err != nil || r.Action != x.action || !r.Confirmed || !AllowedAction(r.Action, false) || AllowedAction(r.Action, true) || r.Version != 1 {
			t.Fatalf("local setup action was not restricted: %+v: %v", r, err)
		}
	}
}
