package b2svc

import (
	"runtime"
	"testing"
)

func TestDiagnosticsService_GetReport(t *testing.T) {
	svc := NewDiagnosticsService(nil)
	rep := svc.GetReport()

	if rep.AppVersion != AppVersion {
		t.Fatalf("AppVersion = %q, want %q", rep.AppVersion, AppVersion)
	}
	if rep.OS != runtime.GOOS || rep.Arch != runtime.GOARCH {
		t.Fatalf("OS/Arch = %s/%s, want %s/%s", rep.OS, rep.Arch, runtime.GOOS, runtime.GOARCH)
	}
	if rep.SDKModule != BlazerModulePath || rep.SDKVersion == "" {
		t.Fatalf("unexpected SDK metadata: %+v", rep)
	}
	if rep.KeyringBackend == "" || len(rep.Capabilities) == 0 {
		t.Fatalf("expected keyring backend and capabilities, got %+v", rep)
	}
}
