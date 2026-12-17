//go:build e2e

package e2e

import (
	"encoding/binary"
	"math"
	"strings"
	"testing"
)

// dialBodyAllowlist are the dial body keys the telephony-only boundary (#114)
// permits. Any other key, and any add-on key, fails the Journey.
var dialBodyAllowlist = map[string]bool{
	"connection_id": true, "to": true, "from": true, "webhook_url": true,
	"webhook_url_method": true, "command_id": true, "client_state": true,
	"timeout_secs": true, "time_limit_secs": true, "stream_url": true,
	"stream_track": true, "stream_codec": true, "stream_bidirectional_mode": true,
	"stream_bidirectional_codec": true, "stream_bidirectional_sampling_rate": true,
	"stream_bidirectional_target_legs": true, "stream_auth_token": true,
	"stream_establish_before_call_originate": true, "enable_reconnect": true,
	"retry_on_timeout": true,
}

// assertDialBodyTelephonyOnly fails when a dial body has a key outside the
// allowlist. It names the offending keys.
func assertDialBodyTelephonyOnly(t *testing.T, body map[string]any) {
	t.Helper()
	var extra []string
	for k := range body {
		if !dialBodyAllowlist[k] {
			extra = append(extra, k)
		}
	}
	if len(extra) > 0 {
		t.Fatalf("dial body has keys outside the telephony allowlist: %v", extra)
	}
}

// assertInstructionsCarryBrief checks the instructions the app sent to the
// provider contain the brief fields and are over 20 KB.
func assertInstructionsCarryBrief(t *testing.T, instr string) {
	t.Helper()
	for _, want := range []string{"Confirm the appointment", "Do not share payment details", "en-US"} {
		if !strings.Contains(instr, want) {
			t.Fatalf("instructions lack %q", want)
		}
	}
	if len(instr) < 20*1024 {
		t.Fatalf("instructions = %d bytes, want the over-20KB context", len(instr))
	}
}

// assertVoiceConnProtocol checks the connection is the one the mode expects.
func assertVoiceConnProtocol(t *testing.T, c VoiceConn, protocol string) {
	t.Helper()
	if c.Protocol != simLabel(protocol) {
		t.Fatalf("voice connection protocol = %q, want %q", c.Protocol, simLabel(protocol))
	}
}

// assertNoTranscriptionSeen fails when the app asked the provider for billed
// transcription (#114).
func assertNoTranscriptionSeen(t *testing.T, c VoiceConn) {
	t.Helper()
	if c.TranscriptionSeen {
		t.Fatal("provider session requested billed transcription (#114 forbids it)")
	}
}

// assertTelnyxClean fails when the Telnyx simulator recorded any request it
// did not expect.
func assertTelnyxClean(t *testing.T, st TelnyxState) {
	t.Helper()
	if len(st.Unexpected) != 0 {
		t.Fatalf("telnyx sim saw unexpected requests: %v", st.Unexpected)
	}
}

// assertWAV checks a recording: canonical RIFF/WAVE, PCM, two channels, the
// stated rate, and audible energy on both channels.
func assertWAV(t *testing.T, b []byte, wantRate int) wavInfo {
	t.Helper()
	if len(b) < 44 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" ||
		string(b[12:16]) != "fmt " || string(b[36:40]) != "data" {
		t.Fatalf("not a canonical WAV header: %q", b[:min(len(b), 44)])
	}
	channels := int(binary.LittleEndian.Uint16(b[22:24]))
	bits := int(binary.LittleEndian.Uint16(b[34:36]))
	rate := int(binary.LittleEndian.Uint32(b[24:28]))
	if channels != 2 || bits != 16 {
		t.Fatalf("WAV format = %d channels %d-bit, want stereo 16-bit", channels, bits)
	}
	if rate != wantRate {
		t.Fatalf("WAV rate = %d, want %d", rate, wantRate)
	}
	if n := int(binary.LittleEndian.Uint32(b[40:44])); n != len(b)-44 {
		t.Fatalf("data chunk says %d bytes, file has %d", n, len(b)-44)
	}
	var w wavInfo
	pcm := b[44:]
	for i := 0; i+4 <= len(pcm); i += 4 {
		w.ch0 = append(w.ch0, int16(binary.LittleEndian.Uint16(pcm[i:])))
		w.ch1 = append(w.ch1, int16(binary.LittleEndian.Uint16(pcm[i+2:])))
	}
	w.rate = rate
	return w
}

// wavInfo is the decoded stereo recording. ch0 is the remote party, ch1 the agent.
type wavInfo struct {
	rate     int
	ch0, ch1 []int16
}

// assertEnergyBothChannels fails unless each channel has speech-level energy
// somewhere in the recording.
func assertEnergyBothChannels(t *testing.T, w wavInfo) {
	t.Helper()
	const audibleRMS = 500.0
	if r := rms(w.ch0); r < audibleRMS {
		t.Fatalf("remote channel RMS = %.1f, want audible speech", r)
	}
	if r := rms(w.ch1); r < audibleRMS {
		t.Fatalf("agent channel RMS = %.1f, want audible speech", r)
	}
}

// rms is the root-mean-square level of s.
func rms(s []int16) float64 {
	if len(s) == 0 {
		return 0
	}
	var sum float64
	for _, v := range s {
		sum += float64(v) * float64(v)
	}
	return math.Sqrt(sum / float64(len(s)))
}
