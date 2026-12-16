//go:build !windows

package main

import "net/netip"

func localDashboardOwner(client, server netip.AddrPort) bool { return false }
