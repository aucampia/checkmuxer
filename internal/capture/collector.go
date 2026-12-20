package capture

import (
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

// pollInterval is how often a quiet collector checks whether to stop.
const pollInterval = 250 * time.Millisecond

// Stream is one FIFO the collector reads, and where it echoes what it reads.
type Stream struct {
	FIFO string
	Echo io.Writer
}

// Collector reads a session's FIFOs into its log, and echoes each to the
// job log.
type Collector struct {
	Streams []Stream
	Log     string
	// Stop is closed to make the collector read what is left and return.
	Stop <-chan struct{}
	// Gone says the scope's session has ended, so no `end` will come.
	Gone func() bool
	// Ready, when set, is called once the log and every FIFO are open, so
	// a writer that opens a FIFO from then on finds a reader.
	Ready func()
}

// Run collects until Stop is closed or Gone says so, then reads what is
// left in the FIFOs and returns.
func (c Collector) Run() error {
	f, err := openLog(c.Log)
	if err != nil {
		return err
	}
	defer f.Close()

	var (
		stopping atomic.Bool
		wg       sync.WaitGroup
		errs     = make([]error, len(c.Streams))
	)

	fifos := make([]*os.File, 0, len(c.Streams))

	for _, s := range c.Streams {
		fifo, err := openFIFO(s.FIFO)
		if err != nil {
			for _, f := range fifos {
				err = errors.Join(err, f.Close())
			}

			return err
		}

		fifos = append(fifos, fifo)
	}

	if c.Ready != nil {
		c.Ready()
	}

	for i, s := range c.Streams {
		fifo := fifos[i]
		log := NewLineLog(f)

		wg.Go(func() {
			defer fifo.Close()

			echo := &writerNoFail{w: s.Echo}
			drainErr := drain(fifo, echo, log, &stopping)
			log.Flush()
			errs[i] = errors.Join(drainErr, log.Err(), echo.err)
		})
	}

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

wait:
	for {
		select {
		case <-c.Stop:
			break wait
		case <-ticker.C:
			if c.Gone != nil && c.Gone() {
				break wait
			}
		}
	}

	stopping.Store(true)
	wg.Wait()

	return errors.Join(errs...)
}

// openFIFO opens a FIFO for reading and writing, so it never reads end of
// file between writers, and without blocking, so reads can time out.
func openFIFO(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}

	return os.NewFile(uintptr(fd), path), nil
}

// drain copies from the FIFO to echo and log until stopping is set and a
// read finds nothing more.
func drain(fifo *os.File, echo *writerNoFail, log *LineLog, stopping *atomic.Bool) error {
	buf := make([]byte, 32*1024)

	for {
		if err := fifo.SetReadDeadline(time.Now().Add(pollInterval)); err != nil {
			return err
		}

		n, err := fifo.Read(buf)
		if n > 0 {
			echo.put(buf[:n])
			log.put(buf[:n])

			continue
		}

		switch {
		case errors.Is(err, os.ErrDeadlineExceeded):
			// Every writer has closed by the time the last end stops the
			// collector, so a quiet FIFO then holds nothing more.
			if stopping.Load() {
				return nil
			}
		case err != nil:
			return err
		}
	}
}
