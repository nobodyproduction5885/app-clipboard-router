//go:build windows

package qualification

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"clipboard.local/router/internal/core"
	"clipboard.local/router/internal/win"
)

type AcceptanceSummary struct {
	SchemaVersion int    `json:"schemaVersion"`
	Product       string `json:"product"`
	Time          string `json:"at"`
	Compiler      string `json:"compiler"`
	Status        string `json:"status"`
	Native        string `json:"nativeFixture"`
	Workflow      string `json:"managedWorkflowFixture"`
	Clipboard     string `json:"realTextClipboard"`
	LiveSetup     string `json:"isolatedLiveSetup"`
	LiveSetupFile string `json:"liveSetupReport,omitempty"`
	Edge          string `json:"installedEdge"`
	GUI           string `json:"desktopGUIWorkflow"`
	NativeFile    string `json:"nativeReport"`
	WorkflowFile  string `json:"workflowReport"`
	ClipboardFile string `json:"clipboardReport,omitempty"`
}

// Acceptance is the product-owned automation entrypoint. It deliberately does
// not drive arbitrary browser profiles or execute text supplied in a work order.
// All child fixtures use new, protected directories; existing evidence is never
// overwritten. Failure keeps the earlier attempt and does not fake later PASS.
func Acceptance(out, pwsh string, includeClipboard, includeLiveSetup bool) (*AcceptanceSummary, error) {
	if !filepath.IsAbs(out) || strings.HasPrefix(out, `\\`) {
		return nil, errors.New("acceptance requires a new absolute local evidence directory")
	}
	if err := win.NoReparse(out); err != nil {
		return nil, err
	}
	if err := os.Mkdir(out, 0700); err != nil {
		return nil, fmt.Errorf("Acceptance directory must not exist: %w", err)
	}
	if err := win.PrivateDir(out); err != nil {
		return nil, err
	}
	result := &AcceptanceSummary{
		SchemaVersion: 1, Product: "app-clipboard-router", Time: core.Timestamp(time.Now()),
		Compiler: runtime.Version(), Status: "NOT_RUN", Native: "NOT_RUN", Workflow: "NOT_RUN",
		Clipboard: "NOT_RUN", LiveSetup: "NOT_RUN", Edge: "NOT_RUN", GUI: "NOT_RUN",
		NativeFile: "native/native-self-test.json", WorkflowFile: "workflow/workflow-smoke.json",
	}
	store := func() (*AcceptanceSummary, error) {
		b, err := json.MarshalIndent(result, "", "  ")
		if err == nil {
			err = os.WriteFile(filepath.Join(out, "acceptance-summary.json"), b, 0600)
		}
		if err != nil {
			return result, err
		}
		if result.Status != "PASS" {
			return result, errors.New("Not all requested acceptance fixtures passed; see retained per-lane evidence")
		}
		return result, nil
	}
	native, err := Run(filepath.Join(out, "native"), pwsh)
	if native != nil {
		result.Native = native.Status
	}
	if err != nil || native == nil || native.Status != "PASS" || native.Cleanup != "PASS" {
		result.Status = result.Native
		return store()
	}
	workflow, err := Workflow(filepath.Join(out, "workflow"), pwsh)
	if workflow != nil {
		result.Workflow = workflow.Status
	}
	if err != nil || workflow == nil || workflow.Status != "PASS" || workflow.Cleanup != "PASS" {
		result.Status = result.Workflow
		return store()
	}
	if includeLiveSetup {
		result.LiveSetupFile = "live-setup/live-setup.json"
		live, err := LiveSetup(filepath.Join(out, "live-setup"), pwsh)
		if live != nil {
			result.LiveSetup = live.Status
		}
		if err != nil || live == nil || live.Status != "PASS" || live.Cleanup != "PASS" {
			result.Status = result.LiveSetup
			return store()
		}
	}
	if includeClipboard {
		result.ClipboardFile = "clipboard/clipboard-smoke.json"
		clipboard, err := Clipboard(filepath.Join(out, "clipboard"))
		if clipboard != nil {
			result.Clipboard = clipboard.NativeClipboard
			if clipboard.Status != "PASS" {
				result.Clipboard = clipboard.Status
			}
		}
		if err != nil || clipboard == nil || result.Clipboard != "PASS" {
			result.Status = result.Clipboard
			return store()
		}
	}
	result.Status = "PASS"
	return store()
}
