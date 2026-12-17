package main

import (
	"bytes"
	"encoding/binary"
	"strings"
)

var (
	gatewayIP  = [4]byte{10, 77, 0, 1}
	guestIP    = [4]byte{10, 77, 0, 2}
	gatewayMAC = [6]byte{2, 0, 0, 77, 0, 1}
)

func ipChecksum(b []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum > 0xffff {
		sum = sum>>16 + sum&0xffff
	}
	return ^uint16(sum)
}

// dhcpReply answers a DHCP DISCOVER/REQUEST from the guest with the fixed
// lease. Anything that is not a well-formed request for that lease yields nil,
// so a foreign server address or address is never acknowledged.
func dhcpReply(frame []byte, guestMAC [6]byte, searchDomain string) []byte {
	if len(frame) < 282 || frame[12] != 8 || frame[13] != 0 || frame[14] != 0x45 ||
		frame[20]&0x3f != 0 || frame[21] != 0 || frame[23] != 17 ||
		!bytes.Equal(frame[34:38], []byte{0, 68, 0, 67}) {
		return nil
	}
	udp := int(binary.BigEndian.Uint16(frame[38:]))
	if udp < 248 || int(binary.BigEndian.Uint16(frame[16:])) != udp+20 || 34+udp > len(frame) {
		return nil
	}
	boot := frame[42 : 34+udp]
	if !bytes.Equal(boot[:3], []byte{1, 1, 6}) || !bytes.Equal(boot[236:240], []byte{99, 130, 83, 99}) ||
		!bytes.Equal(boot[28:34], guestMAC[:]) || !bytes.Equal(frame[6:12], guestMAC[:]) {
		return nil
	}
	var kind byte
	var requested, server []byte
	opts := boot[240:]
	for len(opts) > 0 {
		code := opts[0]
		if code == 255 {
			break
		}
		if code == 0 {
			opts = opts[1:]
			continue
		}
		if len(opts) < 2 || len(opts) < 2+int(opts[1]) {
			return nil
		}
		value := opts[2 : 2+int(opts[1])]
		switch {
		case code == 53 && len(value) == 1:
			kind = value[0]
		case code == 50 && len(value) == 4:
			requested = value
		case code == 54 && len(value) == 4:
			server = value
		}
		opts = opts[2+int(opts[1]):]
	}
	var response byte
	switch kind {
	case 1:
		response = 2
	case 3:
		if server != nil && !bytes.Equal(server, gatewayIP[:]) {
			return nil
		}
		if requested == nil {
			requested = boot[12:16]
		}
		if !bytes.Equal(requested, guestIP[:]) {
			return nil
		}
		response = 5
	default:
		return nil
	}
	body := make([]byte, 240)
	copy(body, []byte{2, 1, 6})
	copy(body[4:12], boot[4:12])
	copy(body[16:20], guestIP[:])
	copy(body[28:34], boot[28:34])
	copy(body[236:240], []byte{99, 130, 83, 99})
	body = append(body,
		53, 1, response,
		54, 4, 10, 77, 0, 1,
		51, 4, 0, 0, 14, 16,
		1, 4, 255, 255, 255, 0,
		3, 4, 10, 77, 0, 1,
		6, 4, 10, 77, 0, 1)
	if searchDomain != "" {
		body = append(body, 15, byte(len(searchDomain)))
		body = append(body, searchDomain...)
		body = append(body, 119, byte(len(searchDomain)+2))
		for label := range strings.SplitSeq(searchDomain, ".") {
			body = append(body, byte(len(label)))
			body = append(body, label...)
		}
		body = append(body, 0)
	}
	body = append(body, 255)
	for len(body) < 300 {
		body = append(body, 0)
	}
	out := make([]byte, 42, 42+len(body))
	for i := 0; i < 6; i++ {
		out[i] = 255
	}
	copy(out[6:12], gatewayMAC[:])
	out[12], out[13] = 8, 0
	out[14] = 0x45
	binary.BigEndian.PutUint16(out[16:], uint16(28+len(body)))
	out[22], out[23] = 64, 17
	copy(out[26:30], gatewayIP[:])
	copy(out[30:34], []byte{255, 255, 255, 255})
	binary.BigEndian.PutUint16(out[24:], ipChecksum(out[14:34]))
	out[35], out[37] = 67, 68
	binary.BigEndian.PutUint16(out[38:], uint16(8+len(body)))
	return append(out, body...)
}
