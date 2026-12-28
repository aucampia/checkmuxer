package cli

import (
	"errors"
	"slices"
	"strings"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

// step is one part of a changePlan: its name, for the report when the
// command stops, and what it changes.
type step struct {
	name string
	do   func() error
}

// changePlan is what a command changes, worked out from what it read and
// checked as a whole before anything changes. apply runs its parts in the
// order of its fields, the one order every command changes things in: a
// holder gets a key before anything loses one, the record says who holds
// what before the file a run again would need goes, and a command that finds
// nothing to change still goes through to its end.
type changePlan struct {
	// key gets a new key from the browser.
	key *step
	// install waits until the app is installed.
	install *step
	// give gives holders the key: each secret before its fingerprint, and
	// the organization's credentials before a repository's own are deleted.
	give *step
	// take deletes credentials, or takes a repository off a selection.
	take *step
	// uninstall uninstalls the app.
	uninstall *step
	// store puts the key in the key store.
	store *step
	// settle marks the keys nothing holds any more.
	settle *step
	// record saves the App record.
	record *step
	// cleanup deletes a key file only the holders are to keep.
	cleanup *step
	// failed, when set, is given the error that stopped the plan, to keep
	// what the changes that went through made so, and to say what finishes
	// the job.
	failed func(error) error
}

// applyPlan runs the plan's steps, reporting each done as it goes, and stops
// at the first that fails.
func (s *appSession) applyPlan(p changePlan) error {
	var steps []*step

	for _, st := range []*step{p.key, p.install, p.give, p.take, p.uninstall, p.store, p.settle, p.record, p.cleanup} {
		if st != nil {
			steps = append(steps, st)
		}
	}

	if s.apply {
		names := make([]string, 0, len(steps))
		for _, st := range steps {
			names = append(names, st.name)
		}

		s.plan(names...)
	}

	for _, st := range steps {
		if err := st.do(); err != nil {
			if p.failed != nil {
				return p.failed(err)
			}

			return err
		}

		s.stepDone()
	}

	if !s.apply {
		s.sayf("\nNothing was changed; run it again with --apply.")
	}

	return nil
}

// recordHeld saves, after err stopped a command, that holder holds
// fingerprint, which a change that went through made so; run again, the
// command then knows the secret is the app's, though nothing beside it says
// which key it holds. After a rate limit, the record gets that alone, and
// nothing a read decided. It returns err, with a failure to save.
func (s *appSession) recordHeld(rec *appRecord, app *ghapp.App, fingerprint, holder string, err error) error {
	if s.limits.Err() != nil {
		if rerr := s.rereadRecord(rec); rerr != nil {
			return errors.Join(err, rerr)
		}

		recorded := rec.Record.Find(app.ServerURL, app.Owner)
		if recorded == nil {
			// The app the secret was set for, which the record didn't have.
			unrecorded := *app
			unrecorded.Keys = []*ghapp.KeyEntry{}
			recorded = &unrecorded
			rec.Record.Apps = append(rec.Record.Apps, recorded)
		}

		app = recorded
	}

	app.AddHolder(fingerprint, holder)

	if serr := s.saveRecordOfChanges(rec); serr != nil {
		return errors.Join(err, serr)
	}

	return err
}

// recordUnnamed records that a holder still holds the key whose variable was
// deleted before setting its secret failed, when it had a secret.
func (s *appSession) recordUnnamed(rec *appRecord, app *ghapp.App, secret bool, err error) error {
	if unnamed, ok := errors.AsType[*unnamedKeyError](err); ok && secret {
		return s.recordHeld(rec, app, unnamed.was, unnamed.holder, err)
	}

	return err
}

// holds says whether the App record says holder holds fingerprint.
func holds(app *ghapp.App, fingerprint, holder string) bool {
	k := app.Key(fingerprint)

	return k != nil && slices.ContainsFunc(k.Holders, func(h string) bool { return strings.EqualFold(h, holder) })
}

// holdsStored says whether the App record says holder holds the stored key.
func holdsStored(app *ghapp.App, holder string) bool {
	k := app.StoredKey()

	return k != nil && holds(app, k.Fingerprint, holder)
}
