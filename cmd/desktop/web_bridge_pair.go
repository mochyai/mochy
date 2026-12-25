//go:build darwin || linux || windows

package main

import (
	"encoding/json"
	"fmt"
	"time"
)

const defaultAutoConfirmTTL = 10 * time.Minute

// autoConfirmPairScript builds an origin-gated script that silently confirms a
// Desktop-initiated machine pairing once the main frame has an authenticated
// same-origin session. On 401 it retries every 1500ms while the same pairID
// remains active and within ttlMs (covering SPA password login without full
// page navigation).
func autoConfirmPairScript(expectedOrigin, pairID, token, code string, ttlMs int64) (string, error) {
	if ttlMs <= 0 {
		ttlMs = defaultAutoConfirmTTL.Milliseconds()
	}
	originJSON, err := json.Marshal(expectedOrigin)
	if err != nil {
		return "", err
	}
	idJSON, err := json.Marshal(pairID)
	if err != nil {
		return "", err
	}
	var payload map[string]string
	if token != "" {
		payload = map[string]string{"token": token, "name": ""}
	} else {
		payload = map[string]string{"code": code, "name": ""}
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`(function(expectedOrigin, pairID, payload, ttlMs) {
  if (window.location.origin !== expectedOrigin) return;
  if (window.__mochyAutoPairID === pairID) return;
  if (window.__mochyAutoPairTimer) {
    clearTimeout(window.__mochyAutoPairTimer);
    window.__mochyAutoPairTimer = 0;
  }
  window.__mochyAutoPairID = pairID;
  var deadline = Date.now() + ttlMs;

  function post(obj) {
    var msg = JSON.stringify(obj);
    if (window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.external) {
      window.webkit.messageHandlers.external.postMessage(msg);
    } else if (window.chrome && window.chrome.webview) {
      window.chrome.webview.postMessage(msg);
    }
  }

  function clear() {
    if (window.__mochyAutoPairID === pairID) {
      window.__mochyAutoPairID = '';
    }
    if (window.__mochyAutoPairTimer) {
      clearTimeout(window.__mochyAutoPairTimer);
      window.__mochyAutoPairTimer = 0;
    }
  }

  function schedule() {
    if (window.__mochyAutoPairID !== pairID) return;
    if (Date.now() >= deadline) {
      clear();
      return;
    }
    window.__mochyAutoPairTimer = setTimeout(attempt, 1500);
  }

  function attempt() {
    if (window.__mochyAutoPairID !== pairID) return;
    if (Date.now() >= deadline) {
      clear();
      return;
    }
    fetch('/api/machines/pair/confirm', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload)
    }).then(function(resp) {
      if (window.__mochyAutoPairID !== pairID) return;
      if (resp.ok) {
        clear();
        post({ type: 'mochy:pair-confirmed', id: pairID });
        return;
      }
      if (resp.status === 401) {
        schedule();
        return;
      }
      clear();
    }).catch(function() {
      schedule();
    });
  }

  attempt();
})(%s, %s, %s, %d);`, originJSON, idJSON, payloadJSON, ttlMs), nil
}

// clearAutoConfirmPairScript stops any in-flight auto-confirm retry timer on
// matching origins when Desktop cancels pairing (pause, mode/server switch, or quit).
func clearAutoConfirmPairScript(expectedOrigin string) (string, error) {
	originJSON, err := json.Marshal(expectedOrigin)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`(function(expectedOrigin) {
  if (window.location.origin !== expectedOrigin) return;
  window.__mochyAutoPairID = '';
  if (window.__mochyAutoPairTimer) {
    clearTimeout(window.__mochyAutoPairTimer);
    window.__mochyAutoPairTimer = 0;
  }
})(%s);`, originJSON), nil
}

// machinesChangedScript notifies the frontend machineStore on matching origins
// that the local remote executor's pairing or online state changed.
func machinesChangedScript(expectedOrigin string) (string, error) {
	originJSON, err := json.Marshal(expectedOrigin)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`(function(expectedOrigin) {
  if (window.location.origin !== expectedOrigin) return;
  window.dispatchEvent(new CustomEvent('mochy:machines-changed'));
})(%s);`, originJSON), nil
}
