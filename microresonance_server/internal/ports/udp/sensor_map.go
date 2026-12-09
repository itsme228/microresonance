package udp

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// ParseSensorMap разбирает строку вида "192.168.200.207=3,192.168.200.206=4".
func ParseSensorMap(s string) (map[string]uint8, error) {
	m := map[string]uint8{}
	if s == "" {
		return m, nil
	}
	for _, pair := range strings.Split(s, ",") {
		ip, idStr, ok := strings.Cut(strings.TrimSpace(pair), "=")
		parsed := net.ParseIP(ip)
		id, err := strconv.ParseUint(idStr, 10, 8)
		if !ok || parsed == nil || err != nil {
			return nil, fmt.Errorf("bad entry %q, want ip=id", pair)
		}
		m[parsed.String()] = uint8(id)
	}
	return m, nil
}
