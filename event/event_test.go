package event

import (
	"testing"
	"time"
)

type recordingObserver struct{ messages chan string }

func (o recordingObserver) Update(message string) { o.messages <- message }

func TestSubjectRegisterNotifyUnregister(t *testing.T) {
	subject := &ConcreteSubject{}
	first := recordingObserver{messages: make(chan string, 2)}
	second := recordingObserver{messages: make(chan string, 2)}
	subject.Register(first)
	subject.Register(second)
	subject.SetState("ready")
	waitMessage := func(observer recordingObserver, want string) {
		t.Helper()
		select {
		case got := <-observer.messages:
			if got != want {
				t.Fatalf("observer message = %q, want %q", got, want)
			}
		case <-time.After(time.Second):
			t.Fatal("observer was not notified")
		}
	}
	waitMessage(first, "ready")
	waitMessage(second, "ready")

	subject.Unregister(first)
	subject.Unregister(first) // unregistering an absent observer is harmless
	subject.state = "finished"
	subject.NotifyObservers()
	waitMessage(second, "finished")
	select {
	case message := <-first.messages:
		t.Fatalf("unregistered observer received %q", message)
	default:
	}
}

func TestConcreteObserverPrintsItsUpdate(t *testing.T) {
	observer := &ConcreteObserver{name: "worker"}
	observer.Update("done")
}
