package wiretest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	machineproto "github.com/mochyai/mochy/internal/machine/proto"
)

// A daemon has no account, so /api/machine/ is mounted outside the account
// middleware and answers only to the device key. Starting a pairing is the
// one open route. Past it, no account credential, the launch token in a
// query parameter included, stands in for the device's signature: with the
// account having approved the pairing, poll and finalize still refuse an
// unsigned request with 401 and create nothing, while the signed ones go
// through. The daemon sockets are not behind account auth either: they
// answer a plain request as a socket does, with 400, whatever it carries.
// What a socket does with an unsigned hello is machine/ws's
// TestConnectRejectsBadSignatureAndUnknownMachine.
func TestMachineMountNeedsItsOwnAuth(t *testing.T) {
	t.Parallel()
	db := sqliteDB(t)
	rt := assemble(t, db)
	c := &client{t: t, h: rt.Handler(), credential: token}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	startBody, err := json.Marshal(machineproto.PairStartRequest{PublicKey: pub, Hostname: "pending", OS: "linux", Arch: "arm64", ClientVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	var start machineproto.PairStartResponse
	rec := c.request(http.MethodPost, "/api"+machineproto.PathPairStart, string(startBody), "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &start) != nil {
		t.Fatalf("pair start without an account = %d %s", rec.Code, rec.Body.String())
	}
	c.call(http.MethodPost, "/api/machines/pair/confirm", map[string]string{"code": start.Code, "name": "pending"}, http.StatusOK, nil)
	rows := protectedRows(t, db)
	signed := func(sig []byte) string {
		body, err := json.Marshal(machineproto.PairSignedRequest{PairID: start.PairID, Sig: sig})
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	unsigned := make([]byte, ed25519.SignatureSize)
	type credential struct{ name, header, query string }
	credentials := []credential{
		{"absent", "", ""},
		{"wrong bearer", "Bearer wrong", ""},
		{"account bearer", "Bearer " + token, ""},
		{"other account bearer", "Bearer " + otherToken, ""},
		{"query token", "", "?launch_token=" + token + "&token=" + token},
	}
	send := func(method, path string, cred credential, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), method, "/api"+path+cred.query, strings.NewReader(body))
		if cred.header != "" {
			req.Header.Set("Authorization", cred.header)
		}
		rec := httptest.NewRecorder()
		rt.Handler().ServeHTTP(rec, req)
		return rec
	}
	for _, cred := range credentials {
		for _, path := range []string{machineproto.PathPairPoll, machineproto.PathPairFinalize} {
			t.Run(cred.name+" "+path, func(t *testing.T) {
				rec := send(http.MethodPost, path, cred, signed(unsigned))
				if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "invalid pairing signature") {
					t.Fatalf("%d %s, want 401 invalid pairing signature", rec.Code, rec.Body.String())
				}
			})
		}
		// The current socket, and the old client's, which is told to upgrade.
		for _, path := range []string{machineproto.PathConnect, "/machine/v1/connect"} {
			t.Run(cred.name+" "+path, func(t *testing.T) {
				if rec := send(http.MethodGet, path, cred, ""); rec.Code != http.StatusBadRequest {
					t.Fatalf("%d %s, want 400 from a socket that was not upgraded", rec.Code, rec.Body.String())
				}
			})
		}
	}
	if got := protectedRows(t, db); !slices.Equal(got, rows) {
		t.Fatalf("rows %v, want %v: a refused request changed state", got, rows)
	}

	sign := func(action string) []byte {
		return ed25519.Sign(priv, machinedomain.PairSigningBytes(machinedomain.PairingID(start.PairID), action))
	}
	var polled machineproto.PairPollResponse
	rec = send(http.MethodPost, machineproto.PathPairPoll, credentials[0], signed(sign(machinedomain.PairActionPoll)))
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &polled) != nil || polled.Status != machineproto.PairConfirmed {
		t.Fatalf("signed poll = %d %s, want the approval", rec.Code, rec.Body.String())
	}
	var finalized machineproto.PairFinalizeResponse
	rec = send(http.MethodPost, machineproto.PathPairFinalize, credentials[0], signed(sign(machinedomain.PairActionFinalize)))
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &finalized) != nil || finalized.MachineID == "" {
		t.Fatalf("signed finalize = %d %s, want the machine", rec.Code, rec.Body.String())
	}
	if got := protectedRows(t, db); slices.Equal(got, rows) {
		t.Fatalf("rows %v unchanged by the signed finalize", got)
	}
}
