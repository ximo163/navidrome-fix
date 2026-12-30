package songs

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/navidrome/navidrome/log"
	"github.com/navidrome/navidrome/model"
	"github.com/navidrome/navidrome/utils/slice"
)

const scanRetryDelay = time.Second

// importer scans changed folders in the background. Changes that arrive during a scan share the next
// one, so uploading an album does not start a scan per song.
type importer struct {
	scanner model.Scanner
	mu      sync.Mutex
	pending []importJob
	running bool
}

type importJob struct {
	target model.ScanTarget
	onDone func(ctx context.Context, err error)
	done   chan struct{}
}

// scan queues the folder and returns a channel that closes after it was scanned and onDone returned.
func (i *importer) scan(ctx context.Context, target model.ScanTarget, onDone func(ctx context.Context, err error)) <-chan struct{} {
	job := importJob{target: target, onDone: onDone, done: make(chan struct{})}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.pending = append(i.pending, job)
	if !i.running {
		i.running = true
		go i.run(context.WithoutCancel(ctx))
	}
	return job.done
}

func (i *importer) run(ctx context.Context) {
	for {
		jobs := i.take()
		if len(jobs) == 0 {
			return
		}
		targets := slice.Unique(slice.Map(jobs, func(j importJob) model.ScanTarget { return j.target }))
		err := i.scanFolders(ctx, targets)
		if err != nil {
			log.Error(ctx, "Error scanning changed songs", "targets", targets, err)
		}
		for _, job := range jobs {
			if job.onDone != nil {
				job.onDone(ctx, err)
			}
			close(job.done)
		}
	}
}

func (i *importer) take() []importJob {
	i.mu.Lock()
	defer i.mu.Unlock()
	jobs := slices.Clone(i.pending)
	i.pending = nil
	i.running = len(jobs) > 0
	return jobs
}

// scanFolders waits for a running scan to finish: it may have passed the folder before the change.
func (i *importer) scanFolders(ctx context.Context, targets []model.ScanTarget) error {
	for {
		_, err := i.scanner.ScanFolders(ctx, false, targets)
		if !errors.Is(err, model.ErrAlreadyScanning) {
			return err
		}
		time.Sleep(scanRetryDelay)
	}
}
