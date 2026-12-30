package deploy

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// As seen live: the Client gave up 3.7 s into a switch, while the old engine was stopping. The card was left empty, with
// the model it had asked for never started. A switch that stopped something goes through, asked for by name or by order.
func TestASwitchGoesThroughWhenItsClientLeaves(t *testing.T) {
	type acquire = func(*Manager, context.Context, string, Cause) (Status, func(), error)
	for name, ask := range map[string]acquire{"by name": (*Manager).Acquire, "by order": (*Manager).AcquireInOrder} {
		t.Run(name+", while the old engine stops", func(t *testing.T) {
			m, ex, _ := orderManager(t)
			ex.stopGate = make(chan struct{})
			ctx, leave := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() {
				_, release, err := ask(m, ctx, "inkling", "client:a")
				release()
				done <- err
			}()
			waitFor(t, "the stop of the old engine", func() bool { return ex.stopCount() == 1 })
			leave()
			time.Sleep(20 * time.Millisecond)
			close(ex.stopGate)
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("err %v, want canceled", err)
			}
			waitFor(t, "the model asked for", func() bool {
				return slices.Equal(loadedNames(m), []string{firstName}) && m.statusOf(firstName).State == Ready
			})
		})
		t.Run(name+", while the new engine waits for the card", func(t *testing.T) {
			m, ex, _ := orderManager(t)
			ex.startGate, ex.startEntered = make(chan struct{}), make(chan struct{}, 1)
			ctx, leave := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() {
				_, _, err := ask(m, ctx, "inkling", "client:a")
				done <- err
			}()
			<-ex.startEntered
			leave()
			time.Sleep(20 * time.Millisecond)
			close(ex.startGate)
			<-done
			waitFor(t, "the model asked for", func() bool { return m.statusOf(firstName).State == Ready })
		})
	}
}

// Until the switch stops something, a Client that leaves changes nothing.
func TestASwitchWhoseClientLeavesBeforeItStopsAnythingEnds(t *testing.T) {
	m, ex, _ := orderManager(t)
	_, release, err := m.Acquire(context.Background(), "coder-3d", "client:b")
	if err != nil {
		t.Fatal(err)
	}
	ctx, leave := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := m.Ensure(ctx, "inkling", "client:a")
		done <- err
	}()
	waitFor(t, "the switch to wait", func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.waitKey == laterName })
	leave()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v, want canceled", err)
	}
	release()
	if got := loadedNames(m); !slices.Equal(got, []string{laterName}) || ex.stopCount() != 0 {
		t.Fatalf("loaded %v after %d stops, want %s untouched", got, ex.stopCount(), laterName)
	}
}

// A switch that goes on without its Client still ends with serve, and still gives way to a Down.
func TestASwitchWithoutItsClientEndsWithServeOrADown(t *testing.T) {
	for _, how := range []string{"serve", "down"} {
		t.Run(how, func(t *testing.T) {
			m, ex, _ := orderManager(t)
			base, stop := context.WithCancel(context.Background())
			defer stop()
			m.base = base
			ex.startGate, ex.startEntered = make(chan struct{}), make(chan struct{}, 1)
			ctx, leave := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() {
				_, err := m.Ensure(ctx, "inkling", "client:a")
				done <- err
			}()
			<-ex.startEntered
			leave()
			if how == "serve" {
				stop()
			} else if _, err := m.Down(context.Background(), "inkling"); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("the start did not end")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the start still waits for the card")
			}
		})
	}
}
