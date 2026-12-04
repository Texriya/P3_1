package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

func runLoad(c harnessConfig, duration time.Duration, rps int, captureProfile bool) error {
	if duration < time.Second {
		duration = time.Second
	}
	if rps <= 0 {
		return fmt.Errorf("rps must be positive")
	}
	state, err := readState(c)
	if err != nil {
		return err
	}
	if state.InitialVersion == 0 || len(state.InitialRules) == 0 {
		return fmt.Errorf("prepare must run before load")
	}
	var active activeRulesResponse
	if err := c.getJSON(c.baseURL+"/rulesets/active", &active); err != nil {
		return err
	}
	if active.Version != state.InitialVersion {
		return fmt.Errorf("active version %d at load start, expected %d", active.Version, state.InitialVersion)
	}
	if err := generateArtifacts(c.stateDir); err != nil {
		return err
	}
	cart := generatedCart(20261230, 30)
	if len(cart) != 30 {
		return fmt.Errorf("load cart has %d lines, want 30", len(cart))
	}
	if err := c.getJSON(c.mockURL+"/customers/m7-load-preflight", &map[string]any{}); err != nil {
		return err
	}
	period := time.Second / time.Duration(rps)
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	stop := time.NewTimer(duration)
	defer stop.Stop()
	publishAt := time.NewTimer(duration / 4)
	defer publishAt.Stop()
	var profileAt <-chan time.Time
	if captureProfile {
		timer := time.NewTimer(minDuration(12*time.Second, duration/2))
		defer timer.Stop()
		profileAt = timer.C
	}
	var attempted atomic.Int64
	var failed atomic.Int64
	var mismatches atomic.Int64
	var published atomic.Bool
	var profiling atomic.Bool
	var wait sync.WaitGroup
	var mu sync.Mutex
	latencies := make([]time.Duration, 0, rps*int(duration.Seconds()))
	refs := make([]quoteRef, 0, cap(latencies))
	semaphore := make(chan struct{}, 256)
	var publishErr error
	profileResults := make(chan error, 2)
	start := time.Now()
	loadEnd := start
	running := true
	for running {
		select {
		case <-ticker.C:
			attempted.Add(1)
			select {
			case semaphore <- struct{}{}:
			default:
				failed.Add(1)
				continue
			}
			wait.Add(1)
			go func(index int64) {
				defer wait.Done()
				defer func() { <-semaphore }()
				customer := fmt.Sprintf("m7-load-%06d", index)
				request := quoteRequest{Cart: cart, CustomerID: customer, BranchID: "branch-01", VisitCount: 3}
				var quote quoteResponse
				began := time.Now()
				_, err := c.call(http.MethodPost, c.baseURL+"/quotes", request, &quote)
				elapsed := time.Since(began)
				if err != nil {
					failed.Add(1)
					return
				}
				valid := quote.Version == state.InitialVersion || quote.Version == state.InitialVersion+1
				if !valid || quote.Trace.Version != quote.Version {
					mismatches.Add(1)
				}
				mu.Lock()
				latencies = append(latencies, elapsed)
				refs = append(refs, quoteRef{ID: quote.ID, Version: quote.Version})
				mu.Unlock()
			}(attempted.Load())
		case <-publishAt.C:
			if !published.Load() {
				v, err := c.publish(state.InitialRules)
				if err != nil {
					publishErr = err
				} else if v != state.InitialVersion+1 {
					publishErr = fmt.Errorf("mid-load publish version %d, want %d", v, state.InitialVersion+1)
				}
				published.Store(true)
			}
		case <-profileAt:
			if profiling.CompareAndSwap(false, true) {
				for _, target := range []struct{ url, file string }{{c.app1URL, c.stateDir + "/app1.cpu.pprof"}, {c.app2URL, c.stateDir + "/app2.cpu.pprof"}} {
					target := target
					go func() { profileResults <- c.captureCPUProfile(target.url, target.file) }()
				}
			}
		case <-stop.C:
			running = false
			loadEnd = time.Now()
		}
	}
	wait.Wait()
	profileErrors := 0
	if profiling.Load() {
		for i := 0; i < 2; i++ {
			if err := <-profileResults; err != nil {
				profileErrors++
			}
		}
	}
	if publishErr != nil {
		return publishErr
	}
	if !published.Load() {
		return fmt.Errorf("load ended before mid-load publish")
	}
	var final activeRulesResponse
	deadline := time.Now().Add(10 * time.Second)
	for {
		if err := c.getJSON(c.baseURL+"/rulesets/active", &final); err == nil && final.Version == state.InitialVersion+1 {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("replicas did not converge to version %d", state.InitialVersion+1)
		}
		time.Sleep(200 * time.Millisecond)
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	report := loadReport{TargetRPS: rps, Attempted: int(attempted.Load()), Succeeded: len(latencies), Failed: int(failed.Load()), VersionMismatch: int(mismatches.Load()), BeforeVersion: state.InitialVersion, AfterVersion: final.Version}
	seconds := loadEnd.Sub(start).Seconds()
	if seconds > 0 {
		report.AchievedRPS = float64(report.Attempted) / seconds
	}
	report.P50MS = percentile(latencies, .50)
	report.P95MS = percentile(latencies, .95)
	report.P99MS = percentile(latencies, .99)
	state.PublishedVersion = final.Version
	state.Load = refs
	if err := writeState(c, state); err != nil {
		return err
	}
	if err := saveJSONFile(c.stateDir+"/load-report.json", report); err != nil {
		return err
	}
	data, _ := json.Marshal(report)
	fmt.Printf("LOAD %s\n", data)
	if report.P95MS >= 50 {
		if !captureProfile {
			fmt.Println("PROFILE_REQUIRED=1")
			fmt.Println("CPU profile was not captured; rerun load with -profile to collect diagnostic profiles.")
		} else if profileErrors == 0 {
			fmt.Println("PROFILE_REQUIRED=1")
			fmt.Println("CPU pprof captured from app1 and app2; the pprof top output names the hot pricing symbols.")
		} else {
			fmt.Printf("PROFILE_REQUIRED=1\nPROFILE_ERROR: %d app CPU profile(s) could not be captured\n", profileErrors)
		}
	}
	if report.Succeeded < 100 {
		return fmt.Errorf("only %d successful quote responses during load", report.Succeeded)
	}
	if report.VersionMismatch != 0 {
		return fmt.Errorf("%d load quotes mixed versions", report.VersionMismatch)
	}
	return nil
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func percentile(sorted []time.Duration, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	i := int(float64(len(sorted))*p+.999999) - 1
	if i < 0 {
		i = 0
	}
	if i >= len(sorted) {
		i = len(sorted) - 1
	}
	return float64(sorted[i]) / float64(time.Millisecond)
}
