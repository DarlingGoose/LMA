package tunnel

import "testing"

func TestEventStreamsDoNotConsumeConnectorExecutionCapacity(t *testing.T) {
	session := &liveSession{capacity: 1}
	if !session.tryAcquire() {
		t.Fatal("normal execution slot unavailable")
	}
	for i := 0; i < 8; i++ {
		if !session.tryAcquireEvent() {
			t.Fatalf("event slot %d unavailable", i)
		}
	}
	if session.tryAcquireEvent() {
		t.Fatal("event stream quota exceeded")
	}
	session.release()
	if !session.tryAcquire() {
		t.Fatal("event streams blocked ordinary calls")
	}
	session.release()
	for i := 0; i < 8; i++ {
		session.releaseEvent()
	}
}
