package ade

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"tailscale.com/client/local"
	"tailscale.com/net/tsaddr"
)

// Restrict the public-facing listener to addresses assigned to the WSL TUN interface.
func tailnetListeners(port int) ([]net.Listener, error) {
	iface, err := net.InterfaceByName("tailscale0")
	if err != nil {
		return nil, err
	}
	addresses, err := iface.Addrs()
	if err != nil {
		return nil, err
	}
	var result []net.Listener
	for _, addr := range addresses {
		prefix, err := netip.ParsePrefix(addr.String())
		if err != nil || !tsaddr.IsTailscaleIP(prefix.Addr()) {
			continue
		}
		listener, err := net.Listen("tcp", net.JoinHostPort(prefix.Addr().String(), strconv.Itoa(port)))
		if err != nil {
			for _, l := range result {
				l.Close()
			}
			return nil, err
		}
		result = append(result, listener)
	}
	if len(result) == 0 {
		return nil, errors.New("tailscale0 has no tailnet addresses")
	}
	return result, nil
}
func peerLogin(client *local.Client) func(context.Context, string) string {
	return func(ctx context.Context, remote string) string {
		addr, err := netip.ParseAddrPort(remote)
		if err != nil || !tsaddr.IsTailscaleIP(addr.Addr().Unmap()) {
			return ""
		}
		who, err := client.WhoIs(ctx, remote)
		if err != nil || who.Node == nil || who.UserProfile == nil || len(who.Node.Tags) > 0 {
			return ""
		}
		return who.UserProfile.LoginName
	}
}
func tailnetTLS(client *local.Client, dns string) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if !strings.EqualFold(hello.ServerName, dns) {
			return nil, errors.New("unexpected SNI")
		}
		return client.GetCertificate(hello)
	}}
}
