package telnyxfake

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	ccRESTKey    = "rest-key-for-sim-tests-0001"
	ccControlKey = "control-key-for-sim-tests-02"
	ccConnID     = "conn-sim-1"
	ccCaller     = "+14155550100"
)

func newCC(t *testing.T) (*CallControl, *httptest.Server, *httptest.Server) {
	t.Helper()
	cc, err := NewCallControl(Account{APIKey: ccRESTKey, ControlAPIKey: ccControlKey, ConnectionID: ccConnID, CallerNumber: ccCaller, AppActive: true})
	if err != nil {
		t.Fatal(err)
	}
	rest := httptest.NewServer(cc.REST())
	ctl := httptest.NewServer(cc.Control())
	t.Cleanup(rest.Close)
	t.Cleanup(ctl.Close)
	return cc, rest, ctl
}

func doReq(t *testing.T, method, url, key, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func decodeMap(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
	return m
}

func readState(t *testing.T, ctl *httptest.Server) State {
	t.Helper()
	code, b := doReq(t, http.MethodGet, ctl.URL+"/_sim/state", ccControlKey, "")
	if code != http.StatusOK {
		t.Fatalf("state: %d %s", code, b)
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestNewCallControlValidatesAccount(t *testing.T) {
	ok := Account{APIKey: ccRESTKey, ControlAPIKey: ccControlKey, ConnectionID: ccConnID, CallerNumber: ccCaller}
	if _, err := NewCallControl(ok); err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]Account{
		"no api key":     {ControlAPIKey: ccControlKey, ConnectionID: ccConnID, CallerNumber: ccCaller},
		"no control key": {APIKey: ccRESTKey, ConnectionID: ccConnID, CallerNumber: ccCaller},
		"no connection":  {APIKey: ccRESTKey, ControlAPIKey: ccControlKey, CallerNumber: ccCaller},
		"no caller":      {APIKey: ccRESTKey, ControlAPIKey: ccControlKey, ConnectionID: ccConnID},
		"shared key":     {APIKey: ccRESTKey, ControlAPIKey: ccRESTKey, ConnectionID: ccConnID, CallerNumber: ccCaller},
	} {
		if _, err := NewCallControl(a); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestRESTRequiresBearerKey(t *testing.T) {
	_, rest, _ := newCC(t)
	for _, key := range []string{"", "wrong"} {
		code, _ := doReq(t, http.MethodGet, rest.URL+"/v2/call_control_applications/"+ccConnID, key, "")
		if code != http.StatusUnauthorized {
			t.Fatalf("key %q: %d", key, code)
		}
	}
	code, _ := doReq(t, http.MethodGet, rest.URL+"/v2/call_control_applications/"+ccConnID, "Bearer-only", "")
	if code != http.StatusUnauthorized {
		t.Fatalf("malformed key: %d", code)
	}
}

func TestRESTControlKeyDoesNotOpenREST(t *testing.T) {
	_, rest, _ := newCC(t)
	code, _ := doReq(t, http.MethodGet, rest.URL+"/v2/call_control_applications/"+ccConnID, ccControlKey, "")
	if code != http.StatusUnauthorized {
		t.Fatalf("control key opened REST: %d", code)
	}
}

func TestApplicationRead(t *testing.T) {
	_, rest, _ := newCC(t)
	code, b := doReq(t, http.MethodGet, rest.URL+"/v2/call_control_applications/"+ccConnID, ccRESTKey, "")
	if code != http.StatusOK {
		t.Fatalf("app: %d", code)
	}
	data := decodeMap(t, b)["data"].(map[string]any)
	if data["id"] != ccConnID || data["active"] != true {
		t.Fatalf("app data: %v", data)
	}
	code, _ = doReq(t, http.MethodGet, rest.URL+"/v2/call_control_applications/other", ccRESTKey, "")
	if code != http.StatusNotFound {
		t.Fatalf("other app: %d", code)
	}
}

func TestPhoneNumberLookup(t *testing.T) {
	_, rest, _ := newCC(t)
	code, b := doReq(t, http.MethodGet, rest.URL+"/v2/phone_numbers?filter%5Bphone_number%5D=14155550100", ccRESTKey, "")
	if code != http.StatusOK {
		t.Fatalf("lookup: %d", code)
	}
	data := decodeMap(t, b)["data"].([]any)
	if len(data) != 1 || data[0].(map[string]any)["connection_id"] != ccConnID {
		t.Fatalf("lookup data: %v", data)
	}
	code, b = doReq(t, http.MethodGet, rest.URL+"/v2/phone_numbers?filter%5Bphone_number%5D=19999999999", ccRESTKey, "")
	if code != http.StatusOK || len(decodeMap(t, b)["data"].([]any)) != 0 {
		t.Fatalf("unowned number returned data: %d %s", code, b)
	}
}

func TestDialAssignsIDsAndRecordsBody(t *testing.T) {
	cc, rest, ctl := newCC(t)
	body := `{"connection_id":"conn-sim-1","to":"+14155550111","from":"+14155550100"}`
	code, b := doReq(t, http.MethodPost, rest.URL+"/v2/calls", ccRESTKey, body)
	if code != http.StatusOK {
		t.Fatalf("dial: %d %s", code, b)
	}
	data := decodeMap(t, b)["data"].(map[string]any)
	first, _ := data["call_control_id"].(string)
	if first == "" || data["call_leg_id"] == "" {
		t.Fatalf("dial data: %v", data)
	}
	_, b = doReq(t, http.MethodPost, rest.URL+"/v2/calls", ccRESTKey, body)
	second := decodeMap(t, b)["data"].(map[string]any)["call_control_id"]
	if second == first {
		t.Fatal("two dials shared a control id")
	}
	st := readState(t, ctl)
	if len(st.Dials) != 2 || st.Dials[0].CallControlID != first || st.Dials[0].Body["to"] != "+14155550111" {
		t.Fatalf("dials: %+v", st.Dials)
	}
	_ = cc
}

func TestDialRejectionScripted(t *testing.T) {
	_, rest, ctl := newCC(t)
	script := `{"dial_scripts":{"+14155550199":{"reject_status":422,"reject_code":"21211"}},"status_scripts":{}}`
	if code, _ := doReq(t, http.MethodPut, ctl.URL+"/_sim/script", ccControlKey, script); code != http.StatusNoContent {
		t.Fatalf("script: %d", code)
	}
	code, b := doReq(t, http.MethodPost, rest.URL+"/v2/calls", ccRESTKey, `{"to":"+14155550199"}`)
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("rejected dial: %d", code)
	}
	errs := decodeMap(t, b)["errors"].([]any)
	if errs[0].(map[string]any)["code"] != "21211" {
		t.Fatalf("error body: %s", b)
	}
	st := readState(t, ctl)
	if len(st.Dials) != 1 || st.Dials[0].CallControlID != "" {
		t.Fatalf("rejected dial should record no call id: %+v", st.Dials)
	}
	// Clearing scripts with the e2e cleanup body restores normal dialing: the same
	// number is accepted again. The e2e cleanup relies on this.
	if code, _ := doReq(t, http.MethodPut, ctl.URL+"/_sim/script", ccControlKey, `{"dial_scripts":{},"status_scripts":{}}`); code != http.StatusNoContent {
		t.Fatalf("clear scripts: %d", code)
	}
	code, b = doReq(t, http.MethodPost, rest.URL+"/v2/calls", ccRESTKey, `{"to":"+14155550199"}`)
	if code != http.StatusOK {
		t.Fatalf("dial after clearing scripts: %d %s", code, b)
	}
	if data, _ := decodeMap(t, b)["data"].(map[string]any); data["call_control_id"] == nil || data["call_control_id"] == "" {
		t.Fatalf("dial after clearing scripts: %d %s", code, b)
	}
}

func TestStatusReadScripts(t *testing.T) {
	_, rest, ctl := newCC(t)
	script := `{"dial_scripts":{},"status_scripts":{"v3:gone":{"status_gone":true},"v3:dead":{"not_alive":true}}}`
	doReq(t, http.MethodPut, ctl.URL+"/_sim/script", ccControlKey, script)

	code, _ := doReq(t, http.MethodGet, rest.URL+"/v2/calls/v3:gone", ccRESTKey, "")
	if code != http.StatusNotFound {
		t.Fatalf("gone: %d", code)
	}
	code, b := doReq(t, http.MethodGet, rest.URL+"/v2/calls/v3:dead", ccRESTKey, "")
	if code != http.StatusOK || decodeMap(t, b)["data"].(map[string]any)["is_alive"] != false {
		t.Fatalf("dead: %d %s", code, b)
	}
	code, b = doReq(t, http.MethodGet, rest.URL+"/v2/calls/v3:live", ccRESTKey, "")
	if code != http.StatusOK || decodeMap(t, b)["data"].(map[string]any)["is_alive"] != true {
		t.Fatalf("unscripted should be alive: %d %s", code, b)
	}
	if n := len(readState(t, ctl).Statuses); n != 3 {
		t.Fatalf("status reads recorded: %d", n)
	}
}

func TestHangupRecordedWithBody(t *testing.T) {
	_, rest, ctl := newCC(t)
	code, _ := doReq(t, http.MethodPost, rest.URL+"/v2/calls/v3:x/actions/hangup", ccRESTKey, `{"command_id":"cmd-1"}`)
	if code != http.StatusOK {
		t.Fatalf("hangup: %d", code)
	}
	st := readState(t, ctl)
	if len(st.Hangups) != 1 || st.Hangups[0].CallControlID != "v3:x" || st.Hangups[0].Body["command_id"] != "cmd-1" {
		t.Fatalf("hangups: %+v", st.Hangups)
	}
}

func TestUnexpectedRouteRecordedAndNotFound(t *testing.T) {
	_, rest, ctl := newCC(t)
	code, _ := doReq(t, http.MethodPost, rest.URL+"/v2/calls/v3:x/actions/transfer", ccRESTKey, `{}`)
	if code != http.StatusNotFound {
		t.Fatalf("unexpected route: %d", code)
	}
	st := readState(t, ctl)
	if len(st.Unexpected) != 1 || st.Unexpected[0] != "POST /v2/calls/v3:x/actions/transfer" {
		t.Fatalf("unexpected: %v", st.Unexpected)
	}
}

func TestUnauthorizedRequestsRecorded(t *testing.T) {
	_, rest, ctl := newCC(t)
	doReq(t, http.MethodPost, rest.URL+"/v2/calls", "wrong", `{"to":"+1"}`)
	st := readState(t, ctl)
	if len(st.Requests) != 1 || st.Requests[0].KeyMatched || len(st.Dials) != 0 {
		t.Fatalf("refused dial: requests=%+v dials=%+v", st.Requests, st.Dials)
	}
}

func TestControlRequiresControlKey(t *testing.T) {
	_, _, ctl := newCC(t)
	for _, key := range []string{"", ccRESTKey, "wrong"} {
		if code, _ := doReq(t, http.MethodGet, ctl.URL+"/_sim/state", key, ""); code != http.StatusUnauthorized {
			t.Fatalf("state with %q: %d", key, code)
		}
		if code, _ := doReq(t, http.MethodPut, ctl.URL+"/_sim/reset", key, ""); code != http.StatusUnauthorized {
			t.Fatalf("reset with %q: %d", key, code)
		}
	}
}

func TestResetClearsRecordingAndScripts(t *testing.T) {
	_, rest, ctl := newCC(t)
	doReq(t, http.MethodPut, ctl.URL+"/_sim/script", ccControlKey, `{"dial_scripts":{"+1":{"reject_status":422}}}`)
	doReq(t, http.MethodPost, rest.URL+"/v2/calls/v3:x/actions/transfer", ccRESTKey, `{}`)
	if code, _ := doReq(t, http.MethodPut, ctl.URL+"/_sim/reset", ccControlKey, ""); code != http.StatusNoContent {
		t.Fatalf("reset: %d", code)
	}
	st := readState(t, ctl)
	if len(st.Unexpected) != 0 || len(st.Requests) != 0 || len(st.Dials) != 0 {
		t.Fatalf("reset left state: %+v", st)
	}
	code, _ := doReq(t, http.MethodPost, rest.URL+"/v2/calls", ccRESTKey, `{"to":"+1"}`)
	if code != http.StatusOK {
		t.Fatalf("script survived reset: %d", code)
	}
}
