//go:build !linux

package helper

import (
	"errors"
	"net"
)

// PeerUID is Linux-only; elsewhere every connection is refused.
func PeerUID(net.Conn) (int, error) { return -1, errors.New("peer credentials need Linux") }
