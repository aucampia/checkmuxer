package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"

	"github.com/aucampia/checkmuxer/internal/checks"
	"github.com/aucampia/checkmuxer/internal/config"
	"github.com/aucampia/checkmuxer/internal/state"
)

// maxNameBytes is how much of a check run's name GitHub keeps.
const maxNameBytes = 1024

// checkName is the name part and, when it differs, the full name, as start
// and opened records keep them.
func checkName(cfg config.Config, name string) string {
	if full := cfg.FullName(name); full != name {
		return full
	}

	return ""
}

// warnLongNames warns of a check run whose name GitHub would cut.
type warnLongNames struct {
	checks.Reporter

	log logger
}

// Create implements checks.Reporter.
func (w warnLongNames) Create(ctx context.Context, s checks.Start) (int64, error) {
	if len(s.Name) > maxNameBytes {
		w.log.warning(fmt.Sprintf("%s: GitHub keeps only the first %d bytes of this name, so a required check of all of it never matches",
			s.Name, maxNameBytes))
	}

	return w.Reporter.Create(ctx, s)
}

// namespaces are the job's, as their directories name them.
func namespaces(cfg config.Config) ([]string, error) {
	entries, err := os.ReadDir(cfg.NamespacesDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	var names []string

	for _, e := range entries {
		if name, err := url.PathUnescape(e.Name()); err == nil && e.IsDir() && name != "" {
			names = append(names, name)
		}
	}

	return names, nil
}

// journalOf is the journal of a namespace of the job, or of none.
func journalOf(cfg config.Config, namespace string) state.Journal {
	cfg.Namespace = namespace

	return state.Journal{Dir: filepath.Clean(cfg.JobDir())}
}

// elsewhere looks through the journals of the job's other namespaces, and of
// none, for a session find picks, without their locks: they only grow.
func (sc *sessionContext) elsewhere(find func([]state.Record) *state.Session) (*state.Session, string) {
	names, err := namespaces(sc.cfg)
	if err != nil {
		sc.warnf("could not look in other namespaces: %v", err)
	}

	for _, namespace := range slices.Concat([]string{""}, names) {
		if namespace == sc.cfg.Namespace {
			continue
		}

		records := sc.readOf(namespace)
		if s := find(records); s != nil {
			return s, namespace
		}
	}

	return nil, ""
}

// readOf reads the journal of another namespace, warning of the lines it
// can't read.
func (sc *sessionContext) readOf(namespace string) []state.Record {
	records, errs := journalOf(sc.cfg, namespace).Read()
	for _, e := range errs {
		sc.warnf("%v", e)
	}

	return records
}
