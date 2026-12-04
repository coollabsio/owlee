package accounts

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"
)

// systemResolver sends a UDP TXT query to the first `nameserver` of
// /etc/resolv.conf, else 1.1.1.1. NXDOMAIN is an empty answer, not an error,
// so a deleted record clears verification.
type systemResolver struct{ server string }

func newSystemResolver() *systemResolver {
	server := "1.1.1.1"
	if text, err := os.ReadFile("/etc/resolv.conf"); err == nil {
		for _, line := range strings.Split(string(text), "\n") {
			rest, ok := strings.CutPrefix(strings.TrimSpace(line), "nameserver ")
			if !ok {
				continue
			}
			if fields := strings.Fields(rest); len(fields) > 0 {
				server = fields[0]
				break
			}
		}
	}
	return &systemResolver{server: server}
}

func (s *systemResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	ip, err := netip.ParseAddr(s.server)
	if err != nil {
		return nil, fmt.Errorf("nameserver %s is not an IP address", s.server)
	}
	// A random id and a connected socket keep an off-path sender from forging the answer.
	var idBytes [2]byte
	rand.Read(idBytes[:])
	id := binary.BigEndian.Uint16(idBytes[:])
	query, err := encodeQuery(name, id)
	if err != nil {
		return nil, err
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "udp", netip.AddrPortFrom(ip, 53).String())
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write(query); err != nil {
		return nil, err
	}
	buffer := make([]byte, 4096)
	length, err := conn.Read(buffer)
	if err != nil {
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			return nil, errors.New("DNS lookup timed out")
		}
		return nil, err
	}
	return parseTXTResponse(buffer[:length], id)
}

func encodeQuery(name string, id uint16) ([]byte, error) {
	body := binary.BigEndian.AppendUint16(nil, id)
	body = binary.BigEndian.AppendUint16(body, 0x0100)
	body = binary.BigEndian.AppendUint16(body, 1)
	body = append(body, 0, 0, 0, 0, 0, 0)
	for _, label := range strings.Split(strings.TrimRight(name, "."), ".") {
		if label == "" || len(label) > 63 {
			return nil, errors.New("invalid DNS name")
		}
		body = append(body, byte(len(label)))
		body = append(body, label...)
	}
	body = append(body, 0)
	body = binary.BigEndian.AppendUint16(body, 16)
	return binary.BigEndian.AppendUint16(body, 1), nil
}

func parseTXTResponse(buffer []byte, id uint16) ([]string, error) {
	if len(buffer) < 12 {
		return nil, errors.New("short DNS response")
	}
	if binary.BigEndian.Uint16(buffer[0:2]) != id {
		return nil, errors.New("DNS response id mismatch")
	}
	flags := binary.BigEndian.Uint16(buffer[2:4])
	if flags&0x0200 != 0 {
		return nil, errors.New("DNS response is truncated")
	}
	switch rcode := flags & 0x000f; rcode {
	case 0:
	case 3:
		return []string{}, nil
	default:
		return nil, fmt.Errorf("DNS rcode %d", rcode)
	}
	questions := int(binary.BigEndian.Uint16(buffer[4:6]))
	answers := int(binary.BigEndian.Uint16(buffer[6:8]))
	index := 12
	var err error
	for range questions {
		if index, err = skipName(buffer, index); err != nil {
			return nil, err
		}
		index += 4
		if index > len(buffer) {
			return nil, errors.New("truncated DNS question")
		}
	}
	records := []string{}
	for range answers {
		if index, err = skipName(buffer, index); err != nil {
			return nil, err
		}
		if index+10 > len(buffer) {
			return nil, errors.New("truncated DNS answer")
		}
		kind := binary.BigEndian.Uint16(buffer[index : index+2])
		rdlen := int(binary.BigEndian.Uint16(buffer[index+8 : index+10]))
		index += 10
		end := index + rdlen
		if end > len(buffer) {
			return nil, errors.New("truncated DNS rdata")
		}
		if kind == 16 {
			text, err := decodeTXT(buffer[index:end])
			if err != nil {
				return nil, err
			}
			records = append(records, text)
		}
		index = end
	}
	return records, nil
}

func decodeTXT(rdata []byte) (string, error) {
	var text strings.Builder
	for index := 0; index < len(rdata); {
		length := int(rdata[index])
		index++
		end := index + length
		if end > len(rdata) {
			return "", errors.New("truncated TXT")
		}
		text.WriteString(strings.ToValidUTF8(string(rdata[index:end]), "�"))
		index = end
	}
	return text.String(), nil
}

func skipName(buffer []byte, index int) (int, error) {
	hops := 0
	for {
		if index >= len(buffer) {
			return 0, errors.New("truncated DNS name")
		}
		length := buffer[index]
		if length == 0 {
			return index + 1, nil
		}
		if length&0xc0 == 0xc0 {
			if index+1 >= len(buffer) {
				return 0, errors.New("truncated DNS pointer")
			}
			return index + 2, nil
		}
		hops++
		if hops > 32 {
			return 0, errors.New("DNS name is too long")
		}
		index += 1 + int(length)
	}
}

type syncMap struct {
	mu      sync.Mutex
	records map[string][]string
}

func (m *syncMap) set(key string, values []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.records == nil {
		m.records = make(map[string][]string)
	}
	m.records[key] = values
}

func (m *syncMap) get(key string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string{}, m.records[key]...)
}

func dnsKey(name string) string {
	return asciiLower(strings.TrimRight(name, "."))
}

func asciiLower(text string) string {
	bytes := []byte(text)
	for i, c := range bytes {
		if c >= 'A' && c <= 'Z' {
			bytes[i] = c + 32
		}
	}
	return string(bytes)
}
