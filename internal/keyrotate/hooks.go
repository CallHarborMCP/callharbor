package keyrotate

// crashHook, when set, is called at each named point of a rotation. Returning an
// error stops the rotation there, as if the process had died at that point. Tests
// use it to prove that a resumed run converges, without killing processes or
// sleeping. It is nil in production.
var crashHook func(point string) error

// Named crash points, in the order a rotation reaches them.
const (
	pointAfterSecretsTx     = "after-secrets-tx"
	pointAfterRecordingTemp = "after-recording-temp"
	pointAfterRecordingFile = "after-recording-rename"
	pointAfterFinalTx       = "after-final-tx"
)

func crashPoint(name string) error {
	if crashHook == nil {
		return nil
	}
	return crashHook(name)
}
