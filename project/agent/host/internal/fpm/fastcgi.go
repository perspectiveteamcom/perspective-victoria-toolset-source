package fpm

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func fcgiLength(n int) []byte {
	if n < 128 {
		return []byte{byte(n)}
	}
	return binary.BigEndian.AppendUint32(nil, uint32(n)|0x80000000)
}
func fcgiRecord(kind byte, data []byte) ([]byte, error) {
	if len(data) > 65535 {
		return nil, errors.New("FastCGI request is too large")
	}
	pad := (-len(data)) & 7
	out := []byte{1, kind, 0, 1, byte(len(data) >> 8), byte(len(data)), byte(pad), 0}
	out = append(out, data...)
	return append(out, make([]byte, pad)...), nil
}
func fastCGI(listener, script, scriptName, query string, timeout time.Duration, limit int, out any) error {
	network := "unix"
	if !filepath.IsAbs(listener) {
		host, port, err := net.SplitHostPort(listener)
		p, e := strconv.Atoi(port)
		if err != nil || e != nil || p < 1 || p > 65535 || (host != "127.0.0.1" && host != "::1") {
			return errors.New("FPM probe requires a loopback TCP listener or absolute Unix socket")
		}
		network = "tcp"
	}
	uri := scriptName
	if query != "" {
		uri += "?" + query
	}
	params := map[string]string{"SCRIPT_FILENAME": script, "SCRIPT_NAME": scriptName, "REQUEST_METHOD": "GET", "REQUEST_URI": uri, "QUERY_STRING": query, "SERVER_PROTOCOL": "HTTP/1.1", "GATEWAY_INTERFACE": "CGI/1.1", "REMOTE_ADDR": "127.0.0.1", "SERVER_ADDR": "127.0.0.1", "SERVER_NAME": "localhost", "SERVER_PORT": "80", "CONTENT_LENGTH": "0"}
	var payload []byte
	for k, v := range params {
		payload = append(payload, fcgiLength(len(k))...)
		payload = append(payload, fcgiLength(len(v))...)
		payload = append(payload, k...)
		payload = append(payload, v...)
	}
	deadline := time.Now().Add(timeout)
	conn, err := net.DialTimeout(network, listener, timeout)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err = conn.SetDeadline(deadline); err != nil {
		return err
	}
	for _, r := range []struct {
		kind byte
		data []byte
	}{{1, []byte{0, 1, 0, 0, 0, 0, 0, 0}}, {4, payload}, {4, nil}, {5, nil}} {
		packet, err := fcgiRecord(r.kind, r.data)
		if err != nil {
			return err
		}
		if _, err = conn.Write(packet); err != nil {
			return err
		}
	}
	var buffer bytes.Buffer
	total := 0
	for {
		header := make([]byte, 8)
		if _, err = io.ReadFull(conn, header); err != nil {
			return err
		}
		n := int(binary.BigEndian.Uint16(header[4:6]))
		pad := int(header[6])
		total += 8 + n + pad
		if total > limit {
			return errors.New("FPM probe response exceeds its limit")
		}
		if header[0] != 1 || binary.BigEndian.Uint16(header[2:4]) != 1 {
			return errors.New("unexpected FastCGI response")
		}
		b := make([]byte, n+pad)
		if _, err = io.ReadFull(conn, b); err != nil {
			return err
		}
		b = b[:n]
		switch header[1] {
		case 6:
			buffer.Write(b)
			continue
		case 7:
			if n > 0 {
				return errors.New("FPM emitted an error during the runtime probe; inspect its local error log")
			}
			continue
		case 3:
			if n != 8 || binary.BigEndian.Uint32(b) != 0 || b[4] != 0 {
				return errors.New("FPM did not complete the runtime probe successfully")
			}
		default:
			return errors.New("unexpected FastCGI record type")
		}
		break
	}
	headers, body, ok := bytes.Cut(buffer.Bytes(), []byte("\r\n\r\n"))
	if !ok {
		return errors.New("FPM returned no valid CGI headers")
	}
	statusOK := regexp.MustCompile(`(?i)^Status:\s*200(?:\s|$)`)
	for _, l := range strings.Split(string(headers), "\r\n") {
		if strings.HasPrefix(strings.ToLower(l), "status:") && !statusOK.MatchString(l) {
			return errors.New("unsuccessful FPM probe HTTP status")
		}
	}
	if err = json.Unmarshal(body, out); err != nil {
		return errors.New("FPM probe returned invalid JSON; check pool permissions and prepend configuration")
	}
	return nil
}
