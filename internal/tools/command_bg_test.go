package tools

import (
	"sync"
	"testing"
	"time"
)

func TestBackgroundJobsKillRace(t *testing.T) {
	jobs := NewBackgroundJobs()
	for range 200 {
		job := jobs.add("test job", 0, nil, &streamCollector{}, &streamCollector{}, time.Now())
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			for range 16 {
				if err := jobs.Kill(job.ID); err != nil {
					t.Error(err)
				}
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			jobs.finish(job.ID, 7, nil)
		}()
		close(start)
		wg.Wait()
	}
	rows := jobs.List()
	if len(rows) != 200 || jobs.Live() != 0 {
		t.Fatalf("expected 200 completed jobs, got %d total, %d live", len(rows), jobs.Live())
	}
	for _, row := range rows {
		if !row.Done || row.ExitCode != 7 {
			t.Fatalf("kill lost completion state: %+v", row)
		}
	}
}
