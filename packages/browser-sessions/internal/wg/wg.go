// Package wg makes WireGuard keypairs and the wg-quick config a session VM
// uses to reach its Linode exit.
package wg

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"

	"golang.org/x/crypto/curve25519"
)

// Keypair is a WireGuard private key and its public key, base64 as wg uses.
type Keypair struct {
	Private string
	Public  string
}

// NewKeypair makes a random keypair.
func NewKeypair() (Keypair, error) {
	var priv [32]byte
	if _, err := rand.Read(priv[:]); err != nil {
		return Keypair{}, err
	}
	// Clamp as wg genkey does.
	priv[0] &= 248
	priv[31] = (priv[31] & 127) | 64
	pub, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		return Keypair{}, err
	}
	return Keypair{
		Private: base64.StdEncoding.EncodeToString(priv[:]),
		Public:  base64.StdEncoding.EncodeToString(pub),
	}, nil
}

// Tunnel addresses are fixed: every exit has exactly one peer
// (hosts/linode-exit/configuration.nix).
const (
	ExitAddress = "10.77.0.1"
	VMAddress   = "10.77.0.2"
	Port        = 51820
)

// ExitUserData is the Linode Metadata user-data the exit image reads.
func ExitUserData(exit Keypair, vmPublic string) string {
	return fmt.Sprintf("PRIVATE_KEY=%s\nPEER_PUBLIC_KEY=%s\n", exit.Private, vmPublic)
}

// VMConfig is the wg-quick config of a session VM: all IPv4 through the
// exit at endpoint (an IPv4 address).
func VMConfig(vm Keypair, exitPublic, endpoint string) string {
	return fmt.Sprintf(`[Interface]
PrivateKey = %s
Address = %s/32
MTU = 1380

[Peer]
PublicKey = %s
Endpoint = %s:%d
AllowedIPs = 0.0.0.0/0
PersistentKeepalive = 25
`, vm.Private, VMAddress, exitPublic, endpoint, Port)
}
