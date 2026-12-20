package webservice

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A service is paused while its data is copied. That it is so is written down
// before it is, and undone by whoever finds it.

const (
	resumePatience = time.Minute
	resumeRetry    = 500 * time.Millisecond
	pauseLate      = time.Minute // after which one that was asked for does not come about any more
)

var dockerIDForm = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// pausedService is the record of what is paused while its data is copied.
type pausedService struct {
	Labels     map[string]string `json:"labels"`
	Containers []string          `json:"containers"`
}

// pause pauses what runs of a service, and says whether anything does. What it did
// is undone by resume, by the regular look after backups if that fails, or by the
// next runner.
func (r *DockerRunner) pause(ctx context.Context, rec Record) (resume func(), paused bool, err error) {
	// What was not undone before comes first. It may be undone, and come about again.
	file := r.backupState(r.dataBase(rec) + ".paused")
	earlier, err := r.unpause(ctx, file)
	if err != nil {
		return nil, false, err
	}
	certain := len(earlier) == 0
	containers, err := r.serviceContainers(ctx, rec)
	if err != nil {
		return nil, false, err
	}
	starting := &Error{Code: "STOP_UNCONFIRMED", Message: "the service is just being started again", Retryable: true}
	var running []string
	restarted := map[string]bool{} // by Docker, if it ends
	for _, c := range containers {
		restarted[c.ID] = c.restarted()
		switch {
		case c.State.Restarting:
			return nil, false, starting
		case c.State.Running && !c.State.Paused:
			running = append(running, c.ID)
		}
	}
	if len(running) == 0 {
		return func() {}, false, nil
	}
	all := slices.Compact(slices.Sorted(slices.Values(append(earlier, running...))))
	record, err := json.Marshal(pausedService{Labels: r.labels(rec, false), Containers: all})
	if err != nil {
		return nil, false, err
	}
	// Known before it is so.
	if err := writePrivate(file, record); err != nil {
		return nil, false, err
	}
	resume = func() {
		for began := time.Now(); ; {
			err := r.resume(context.WithoutCancel(ctx), file, certain)
			if err == nil {
				return
			}
			log.Printf("web backup: a service could not be resumed: %v", err)
			if time.Since(began) > resumePatience {
				return // the regular look goes on trying
			}
			select {
			case <-r.builds.ctx.Done(): // the next process does
				return
			case <-time.After(resumeRetry):
			}
		}
	}
	for _, id := range running {
		// Docker does what it was asked for also if nobody waits for it any more.
		err := r.request(context.WithoutCancel(ctx), "POST", "/containers/"+id+"/pause", nil, nil)
		var answer *dockerError
		if err != nil && !errors.As(err, &answer) {
			certain = false
		}
		// One that has ended by itself meanwhile writes nothing either.
		if statusIs(err, 404) || statusIs(err, 409) {
			err = nil
			if restarted[id] {
				err = starting
			}
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			resume()
			return nil, false, err
		}
	}
	return resume, true, nil
}

// resume undoes a pause that there is a record of, and forgets it unless it may
// yet come about.
func (r *DockerRunner) resume(ctx context.Context, file string, forget bool) error {
	_, err := r.unpause(ctx, file)
	if err == nil && forget {
		err = os.Remove(file)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// unpause resumes the containers that such a record has.
func (r *DockerRunner) unpause(ctx context.Context, file string) (containers []string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var paused pausedService
	if err == nil {
		err = json.Unmarshal(data, &paused)
	}
	if err != nil {
		return nil, err
	}
	for _, id := range paused.Containers {
		if !dockerIDForm.MatchString(id) {
			return nil, errors.New("the record of a paused service names no container")
		}
		if err := r.request(ctx, "POST", "/containers/"+id+"/unpause", nil, nil); err != nil && !statusIs(err, 404) && !isNotPaused(err) {
			return nil, err
		}
	}
	return paused.Containers, nil
}

func isNotPaused(err error) bool {
	var answer *dockerError
	return errors.As(err, &answer) && strings.Contains(answer.Message, "is not paused")
}
