// Package client is the Go socket client used by the CLI subcommands.
package client

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"time"

	"github.com/tripab/hh/internal/protocol"
)

// Do performs one request/response round trip over the unix socket.
func Do(sock string, req protocol.Request) (json.RawMessage, error) {
	conn, err := net.DialTimeout("unix", sock, 2*time.Second)
	if err != nil {
		return nil, fmt.Errorf("dialing %s (daemon not running? try `hh install`): %w", sock, err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))

	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Write(append(b, '\n')); err != nil {
		return nil, err
	}
	line, err := bufio.NewReaderSize(conn, 1<<20).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return nil, fmt.Errorf("reading response: %w", err)
	}
	// Surface a server-side error as a Go error.
	var probe protocol.ErrorResponse
	if json.Unmarshal(line, &probe) == nil && probe.Error != "" {
		return nil, fmt.Errorf("daemon: %s", probe.Error)
	}
	return json.RawMessage(line), nil
}

func Top(sock string, windowS int, by string, k int, filter string) (protocol.TopResponse, error) {
	var resp protocol.TopResponse
	raw, err := Do(sock, protocol.Request{
		V: protocol.Version, Cmd: "top",
		WindowS: windowS, By: by, K: k, Filter: filter,
	})
	if err != nil {
		return resp, err
	}
	return resp, json.Unmarshal(raw, &resp)
}

func Status(sock string) (protocol.StatusResponse, error) {
	var resp protocol.StatusResponse
	raw, err := Do(sock, protocol.Request{V: protocol.Version, Cmd: "status"})
	if err != nil {
		return resp, err
	}
	return resp, json.Unmarshal(raw, &resp)
}

func Config(sock string) (protocol.ConfigResponse, error) {
	var resp protocol.ConfigResponse
	raw, err := Do(sock, protocol.Request{V: protocol.Version, Cmd: "config"})
	if err != nil {
		return resp, err
	}
	return resp, json.Unmarshal(raw, &resp)
}
