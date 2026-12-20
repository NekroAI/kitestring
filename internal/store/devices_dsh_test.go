package store

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestSetDeviceToolsInfo_PreservesDSHStatus(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	dev, err := st.CreateDevice(ctx, "nexus-win", "hash-win")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	err = st.SetDeviceToolsInfo(ctx, dev.ID, []protocol.DeviceToolInfo{
		{Tool: protocol.ToolAgy, Installed: true, Version: "1.6.1", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: now},
		{
			Tool:                 protocol.ToolDSH,
			Installed:            true,
			Version:              "0.3.0-rc.4",
			MinVersionOK:         true,
			AuthState:            protocol.AuthUnknown,
			DSHProfiles:          []string{"desktop"},
			DSHConnectedProfiles: []string{"desktop"},
			CheckedAt:            now,
		},
		{Tool: "unknown-tool", Installed: true, CheckedAt: now},
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := st.GetDevice(ctx, dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tools) != 2 {
		t.Fatalf("expected 2 tools (agy + dsh), got %+v", got.Tools)
	}
	dsh := got.Tools[1]
	if dsh.Tool != protocol.ToolDSH || !dsh.Installed || dsh.Version != "0.3.0-rc.4" {
		t.Fatalf("unexpected dsh tool info: %+v", dsh)
	}
	if !slices.Equal(dsh.DSHProfiles, []string{"desktop"}) || !slices.Equal(dsh.DSHConnectedProfiles, []string{"desktop"}) {
		t.Fatalf("unexpected dsh profiles: %+v", dsh)
	}
}
