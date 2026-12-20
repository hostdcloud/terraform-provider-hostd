// Copyright (c) 2026 hostd.cloud
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestStopRequired(t *testing.T) {
	running := vmResourceModel{
		Cores:      types.Int64Value(4),
		RAMGB:      types.Int64Value(8),
		PowerState: types.StringValue("running"),
	}
	withRAM := func(ram int64) vmResourceModel {
		return vmResourceModel{Cores: types.Int64Value(8), RAMGB: types.Int64Value(ram), PowerState: running.PowerState}
	}
	if !stopRequired(vmResourceModel{Cores: types.Int64Value(2), RAMGB: running.RAMGB, PowerState: running.PowerState}, running) {
		t.Fatal("fewer cores on a running VM should need a stop")
	}
	if !stopRequired(vmResourceModel{Cores: running.Cores, RAMGB: types.Int64Value(4), PowerState: running.PowerState}, running) {
		t.Fatal("less RAM on a running VM should need a stop")
	}
	if stopRequired(withRAM(46), running) {
		t.Fatal("more RAM up to 46 GiB should not need a stop")
	}
	if !stopRequired(withRAM(48), running) {
		t.Fatal("RAM above 46 GiB on a running VM should need a stop")
	}
	stopped := vmResourceModel{Cores: types.Int64Value(2), RAMGB: types.Int64Value(64), PowerState: types.StringValue("stopped")}
	if stopRequired(stopped, running) {
		t.Fatal("a change with power_state stopped should be allowed")
	}
	if stopRequired(running, running) {
		t.Fatal("an unchanged VM should not need a stop")
	}
}

func TestLANError(t *testing.T) {
	ctx := context.Background()
	list := func(lans []lanInterfaceModel) types.List {
		t.Helper()
		value, diags := types.ListValueFrom(ctx, types.ObjectType{AttrTypes: lanInterfaceAttrTypes}, lans)
		if diags.HasError() {
			t.Fatal(diags)
		}
		return value
	}
	lan := func(vnet, mode, ip string, gateway bool) lanInterfaceModel {
		addr := types.StringNull()
		if ip != "" {
			addr = types.StringValue(ip)
		}
		return lanInterfaceModel{
			VNet:      types.StringValue(vnet),
			Mode:      types.StringValue(mode),
			IP:        addr,
			IsGateway: types.BoolValue(gateway),
		}
	}
	missing := vmResourceModel{
		WANMode:       types.StringValue("off"),
		LANInterfaces: list([]lanInterfaceModel{lan("a", "select", "", false), lan("b", "auto", "", true)}),
	}
	if missing.lanError(ctx) == "" {
		t.Fatal("select without ip should be rejected")
	}
	two := vmResourceModel{
		WANMode:       types.StringValue("off"),
		LANInterfaces: list([]lanInterfaceModel{lan("a", "auto", "", false), lan("b", "auto", "", false)}),
	}
	if two.lanError(ctx) == "" {
		t.Fatal("two LANs without a gateway should be rejected")
	}
	ok := vmResourceModel{
		WANMode:       types.StringValue("off"),
		LANInterfaces: list([]lanInterfaceModel{lan("a", "select", "10.0.0.10", true), lan("b", "auto", "", false)}),
	}
	if ok.lanError(ctx) != "" {
		t.Fatal(ok.lanError(ctx))
	}
}

func TestWANModeChangeError(t *testing.T) {
	mode := func(value string) types.String { return types.StringValue(value) }
	if wanModeChangeError(mode("ipv4"), mode("dual")) == "" {
		t.Fatal("ipv4 to dual should be rejected")
	}
	if wanModeChangeError(mode("dual"), mode("ipv6")) == "" {
		t.Fatal("dual to ipv6 should be rejected")
	}
	if wanModeChangeError(mode("ipv4"), mode("off")) != "" {
		t.Fatal("ipv4 to off is allowed")
	}
	if wanModeChangeError(mode("off"), mode("dual")) != "" {
		t.Fatal("off to dual is allowed")
	}
}

func TestPlanAddressesKeepsThemWhenWANStays(t *testing.T) {
	state := &vmResourceModel{
		WANMode: types.StringValue("dual"),
		IPv4:    types.StringValue("203.0.113.10"),
		IPv6:    types.StringValue("2001:db8::1"),
	}
	plan := vmResourceModel{WANMode: types.StringValue("dual"), IPv4: types.StringUnknown(), IPv6: types.StringUnknown()}
	planAddresses(&plan, state)
	if plan.IPv4.ValueString() != "203.0.113.10" || plan.IPv6.ValueString() != "2001:db8::1" {
		t.Fatalf("addresses changed: %s %s", plan.IPv4, plan.IPv6)
	}

	off := vmResourceModel{WANMode: types.StringValue("off"), IPv4: types.StringUnknown(), IPv6: types.StringUnknown()}
	planAddresses(&off, state)
	if !off.IPv4.IsNull() || !off.IPv6.IsNull() {
		t.Fatalf("off should clear addresses: %s %s", off.IPv4, off.IPv6)
	}

	created := vmResourceModel{WANMode: types.StringValue("ipv4"), IPv4: types.StringUnknown(), IPv6: types.StringUnknown()}
	planAddresses(&created, nil)
	if !created.IPv4.IsUnknown() || !created.IPv6.IsNull() {
		t.Fatalf("create ipv4: %s %s", created.IPv4, created.IPv6)
	}
}

func TestVMSizeError(t *testing.T) {
	cases := []struct {
		cores, ram, disk int64
		attribute        string
	}{
		{2, 4, 20, ""},
		{4, 16, 400, ""},
		{4, 10, 40, ""},
		{3, 4, 40, "cores"},
		{0, 4, 40, "cores"},
		{2, 1, 20, "ram_gb"},
		{2, 16, 400, ""},
		{2, 17, 20, "ram_gb"},
		{16, 63, 320, ""},
		{2, 4, 30, "os_disk_gb"},
		{4, 8, 20, "os_disk_gb"},
		{2, 4, 420, "os_disk_gb"},
	}
	for _, c := range cases {
		attribute, _ := vmSizeError(types.Int64Value(c.cores), types.Int64Value(c.ram), types.Int64Value(c.disk))
		if attribute != c.attribute {
			t.Errorf("%d vCPU, %d GiB RAM, %d GiB disk: got %q, want %q", c.cores, c.ram, c.disk, attribute, c.attribute)
		}
	}
	if attribute, _ := vmSizeError(types.Int64Unknown(), types.Int64Value(1), types.Int64Value(1)); attribute != "" {
		t.Errorf("unknown cores must skip the check, got %q", attribute)
	}
}

func TestLANErrorWANOffNeedsANetwork(t *testing.T) {
	m := vmResourceModel{
		WANMode:       types.StringValue("off"),
		LANInterfaces: types.ListNull(types.ObjectType{AttrTypes: lanInterfaceAttrTypes}),
	}
	if m.lanError(context.Background()) == "" {
		t.Fatal("wan_mode off without private networks must be refused")
	}
	m.LANInterfaces = types.ListUnknown(types.ObjectType{AttrTypes: lanInterfaceAttrTypes})
	if msg := m.lanError(context.Background()); msg != "" {
		t.Fatalf("unknown private networks must skip the check, got %q", msg)
	}
}
