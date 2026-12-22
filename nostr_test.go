package main

import (
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"testing"
)

// nostrHex is the key for "clanker" in https://ahplummer.com/.well-known/nostr.json.
const nostrHex = "c74636643db7f534e6cbe3dd5d195aa529076b98830e1785fc5dd4842e68197d"

// decodeNpub returns the key in an npub as hex, or "" if it is not valid bech32.
func decodeNpub(s string) string {
	data, ok := strings.CutPrefix(s, "npub1")
	if !ok || len(data) != 58 {
		return ""
	}
	chk := uint32(1)
	step := func(v uint32) {
		top := chk >> 25
		chk = (chk&0x1ffffff)<<5 ^ v
		for i, g := range []uint32{0x3b6a57b2, 0x26508e6d, 0x1ea119fa, 0x3d4233dd, 0x2a1462b3} {
			if top>>i&1 == 1 {
				chk ^= g
			}
		}
	}
	for _, c := range "npub" {
		step(uint32(c) >> 5)
	}
	step(0)
	for _, c := range "npub" {
		step(uint32(c) & 31)
	}
	var key []byte
	var acc, bits uint32
	for i, c := range data {
		v := strings.IndexRune("qpzry9x8gf2tvdw0s3jn54khce6mua7l", c)
		if v < 0 {
			return ""
		}
		step(uint32(v))
		if i >= len(data)-6 {
			continue // checksum
		}
		acc = acc<<5 | uint32(v)
		if bits += 5; bits >= 8 {
			bits -= 8
			key = append(key, byte(acc>>bits))
		}
	}
	if chk != 1 {
		return ""
	}
	return hex.EncodeToString(key)
}

func TestNostrIdentity(t *testing.T) {
	if got := decodeNpub(owner.Nostr.Npub); got != nostrHex {
		t.Errorf("nostrNpub decodes to %q, want %q", got, nostrHex)
	}
	if got := decodeNpub(owner.Nostr.Npub[:len(owner.Nostr.Npub)-1] + "p"); got != "" {
		t.Errorf("accepted a bad checksum: %q", got)
	}
	ts := newTestServer(t, nil, nil)
	for _, path := range []string{"/", "/llms.txt", "/.well-known/mcp.json"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), owner.Nostr.Npub) || !strings.Contains(string(body), owner.Nostr.Address) {
			t.Errorf("%s does not show the Nostr identity", path)
		}
	}
	if _, text := call(t, connect(t, ts), "start_here", nil); !strings.Contains(text, "nostr:"+owner.Nostr.Npub) {
		t.Error("start_here does not link the Nostr identity")
	}
}
