package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

// interrupts are the signals a `github app` command stops on rather than
// dies of: Ctrl-C, SIGTERM and the SIGHUP of a closed terminal. A SIGHUP
// ignored, as under nohup, stays ignored, since catching it would undo that.
func interrupts() []os.Signal {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}

	return signals
}

// samePress is how soon after an interrupt another is taken for the same
// press of Ctrl-C: under `go tool`, it arrives both from the terminal and
// forwarded by go.
const samePress = 500 * time.Millisecond

// holdInterrupts covers a call that an interrupt mustn't cut short: the
// first one only says so, and the next one aborts the call. A SIGHUP never
// aborts it, nor counts as the first: a closing terminal can send several,
// and leaves nobody to have meant it. done ends the cover.
func (s *appSession) holdInterrupts(abort context.CancelFunc) (done func()) {
	return s.holdInterruptsFor(samePress, abort)
}

// holdInterruptsFor is holdInterrupts, taking an interrupt within window of
// the first for the same press.
func (s *appSession) holdInterruptsFor(window time.Duration, abort context.CancelFunc) (done func()) {
	return watchInterrupts(window, func(sig os.Signal) {
		more := "again"
		if sig == syscall.SIGHUP {
			more = "twice"
		}

		s.warnf("getting the new app's id and key, which an interrupt would lose; waiting for it. Interrupt %s to abort.", more)
	}, abort)
}

// watchInterrupts calls first on the first interrupt, and second on the next
// one that someone meant at least window after the first such. A SIGHUP never
// counts as meant: a closing terminal can send several. done ends the watch.
func watchInterrupts(window time.Duration, first func(os.Signal), second func()) (done func()) {
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, interrupts()...)

	stop := make(chan struct{})

	var watching sync.WaitGroup

	watching.Go(func() {
		// When the first interrupt that someone meant came.
		var meant time.Time

		select {
		case sig := <-signals:
			if sig != syscall.SIGHUP {
				meant = time.Now()
			}

			first(sig)
		case <-stop:
			return
		}

		for {
			select {
			case sig := <-signals:
				switch {
				case sig == syscall.SIGHUP:
				case meant.IsZero():
					meant = time.Now()
				case time.Since(meant) >= window:
					second()
					return
				}
			case <-stop:
				return
			}
		}
	})

	return func() {
		signal.Stop(signals)
		close(stop)
		watching.Wait()
	}
}

const theKeyring = "the system keyring"

// errSecondInterrupt is in the errors of a wait that a second interrupt ended.
var errSecondInterrupt = errors.New("after a second interrupt")

// notAsking is why what is no longer asked, after a second interrupt.
func (s *appSession) notAsking(what string) error {
	select {
	case <-s.abandoned:
		return s.giveUp("didn't ask", what)
	default:
		return nil
	}
}

// giveUp is the error of a wait for what that a second interrupt ended, and
// keeps it.
func (s *appSession) giveUp(did, what string) error {
	err := fmt.Errorf("%s %s %w", did, what, errSecondInterrupt)
	s.gaveUp.CompareAndSwap(nil, &err)

	return err
}

// waitLocal waits for fn, which waits on something on this computer that no
// context reaches, such as a keyring's unlock prompt. The first interrupt
// leaves it waiting, and says so once it has lasted; the second leaves fn
// running and returns, so that the command ends as after any failure of it.
// After a second interrupt, fn is not started.
func waitLocal[T any](s *appSession, what string, fn func() (T, error)) (T, error) {
	type result struct {
		v   T
		err error
	}

	var none T

	if err := s.notAsking(what); err != nil {
		return none, err
	}

	done := make(chan result, 1)

	go func() {
		v, err := fn()
		done <- result{v, err}
	}()

	interrupted := s.interrupted

	var notice <-chan time.Time

	for {
		select {
		case r := <-done:
			return r.v, r.err
		case <-interrupted:
			interrupted, notice = nil, time.After(samePress)
		case <-notice:
			more := "again"
			if s.hungUp {
				more = "twice"
			}

			s.warnf("still waiting for %s. Interrupt %s to stop waiting.", what, more)
		case <-s.abandoned:
			return none, s.giveUp("stopped waiting for", what)
		}
	}
}

// keyring runs call against the system keyring, as waitLocal waits.
func (s *appSession) keyring(call func(ghapp.Keyring) error) error {
	_, err := waitLocal(s, theKeyring, func() (struct{}, error) {
		return struct{}{}, call(ghapp.Keyring{})
	})

	return err
}

// keyringGet reads account's key from the system keyring.
func (s *appSession) keyringGet(account string) (*ghapp.Key, error) {
	return waitLocal(s, theKeyring, func() (*ghapp.Key, error) { return ghapp.Keyring{}.Get(account) })
}

// waitForGHToken waits for gh auth token, which may itself wait on a keyring.
func (s *appSession) waitForGHToken(run func() ([]byte, error)) ([]byte, error) {
	return waitLocal(s, "gh auth token", run)
}
