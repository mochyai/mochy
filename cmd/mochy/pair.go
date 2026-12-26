package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

var httpClient = &http.Client{Timeout: 30 * time.Second}

// Pairing timings; variables so tests can shorten them.
var (
	pollInterval = 2 * time.Second
	// defaultPairTTL applies when the server announces no expiry; the server
	// still decides, by answering 404 once the code is gone.
	defaultPairTTL = 10 * time.Minute
)

// stdin is read by the local confirmation prompt; tests replace it.
var stdin io.Reader = os.Stdin

type pairOptions struct {
	yes     bool   // skip the local confirmation prompt (requires account)
	account string // expected account; pairing stops if the code was confirmed by another
}

func (o pairOptions) check() error {
	if o.yes && o.account == "" {
		// Without it, whoever enters the code first would get this computer.
		return errors.New("--yes requires --account, so a code entered by someone else is refused")
	}
	return nil
}

// pair registers a new key with server and saves the pairing once the web
// user confirmed. It returns what was saved.
func pair(ctx context.Context, server string, opts pairOptions) (*config, ed25519.PrivateKey, error) {
	if err := opts.check(); err != nil {
		return nil, nil, err
	}
	started, err := wsclient.StartPair(ctx, httpClient, server, version)
	if err != nil {
		return nil, nil, err
	}
	start := started.Resp
	ttl := started.TTL
	if start.ExpiresIn <= 0 {
		ttl = defaultPairTTL
	}

	u := newUI(os.Stdout)
	copied := ""
	if copyToClipboard(start.Code) == nil {
		copied = " " + u.dim("(copied to clipboard)")
	}
	u.printf("\n%s %s\n\n", u.bold("Pair this computer with"), u.cyan(started.Server))
	u.printf("  %s  %s%s\n", u.dim("One-time code"), u.badge(start.Code), copied)
	u.printf("  %s    %s\n\n", u.dim("Fingerprint"), started.Fingerprint)
	// The verify URL carries a secret: it goes to the browser, never to the
	// screen, so nobody watching can confirm it for their own account.
	opened := start.VerifyURL != "" && openBrowser(start.VerifyURL) == nil
	switch {
	case opened:
		u.printf("Opened the confirmation page in your browser.\nCheck that it shows this fingerprint, then confirm there.\n")
		if start.DevicesURL != "" {
			u.printf("%s\n", u.dim("If it did not open, open "+start.DevicesURL+" and enter the code."))
		} else {
			u.printf("%s\n", u.dim("If it did not open, enter the code on your devices page."))
		}
	case start.DevicesURL != "":
		u.printf("Open %s and enter the code.\n", u.cyan(start.DevicesURL))
	default:
		u.printf("Open %s → Settings → Devices → Add device, and enter the code.\n", u.cyan(started.Server))
	}
	u.printf("\n")

	deadline := time.Now().Add(ttl)
	wait := u.wait("Waiting for confirmation", deadline)
	poll, err := wsclient.WaitConfirmed(ctx, httpClient, wallclock.Clock{}, started, pollInterval, deadline, wait.problem)
	wait.end()
	if err != nil {
		return nil, nil, err
	}

	u.printf("%sThis computer will be connected to account %s as %s.\n", u.okMark(),
		u.bold(strconv.Quote(poll.AccountLabel)), u.bold(strconv.Quote(poll.MachineName)))
	u.printf("%s%s\n", u.warnMark(), u.yellow("Agents in conversations that mount this machine can run any command as you."))
	if opts.account != "" && poll.AccountLabel != opts.account {
		return nil, nil, fmt.Errorf("pairing refused: confirmed by account %q, expected %q", poll.AccountLabel, opts.account)
	}
	// A typed code may have been read off this screen and entered by someone
	// else, so the owner of this computer decides. Through the link only the
	// browser this client opened can have confirmed.
	viaOwnLink := opened && poll.ConfirmedVia == proto.PairViaLink
	if !viaOwnLink && !opts.yes && !confirm(u.bold("Continue? [y/N] ")) {
		return nil, nil, errors.New("pairing cancelled")
	}

	fin, err := wsclient.FinalizePair(ctx, httpClient, started)
	if err != nil {
		return nil, nil, err
	}
	cfg := &config{Server: started.Server, MachineID: fin.MachineID, Name: poll.MachineName}
	if err := commitPairing(cfg, started.Key); err != nil {
		return nil, nil, fmt.Errorf("paired as %s but could not save it (revoke it in Settings → Devices and pair again): %w", fin.MachineID, err)
	}
	u.printf("\n%sPaired as %s %s\n", u.okMark(), u.bold(strconv.Quote(cfg.Name)), u.dim("("+fin.MachineID+")"))
	return cfg, started.Key, nil
}

func confirm(prompt string) bool {
	fmt.Print(prompt)
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}
