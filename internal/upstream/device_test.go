package upstream

import "testing"

func TestWithDevice(t *testing.T) {
	client := &OpenAIBackendAPI{deviceID: "random-device", sessionID: "random-session"}
	client.WithDevice("acct-device", "acct-session")
	if client.deviceID != "acct-device" || client.sessionID != "acct-session" {
		t.Fatalf("device override failed: %s / %s", client.deviceID, client.sessionID)
	}
	client.WithDevice("", "  ")
	if client.deviceID != "acct-device" || client.sessionID != "acct-session" {
		t.Fatalf("empty override should keep values: %s / %s", client.deviceID, client.sessionID)
	}
}
