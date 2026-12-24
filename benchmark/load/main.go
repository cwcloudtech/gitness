// load measures HTTP requests: load <url> <token> <clients> <seconds>. It writes one JSON object.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"
)

func main() {
	url, token := os.Args[1], os.Args[2]
	clients, _ := strconv.Atoi(os.Args[3])
	seconds, _ := strconv.ParseFloat(os.Args[4], 64)
	client := &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: clients}}
	var (
		mu    sync.Mutex
		times []float64
		bad   int
		size  int64
		wg    sync.WaitGroup
	)
	start := time.Now()
	end := start.Add(time.Duration(seconds * float64(time.Second)))
	for range clients {
		wg.Go(func() {
			for time.Now().Before(end) {
				req, _ := http.NewRequest(http.MethodGet, url, nil)
				req.Header.Set("Private-Token", token)
				t := time.Now()
				res, err := client.Do(req)
				ok := err == nil
				var n int64
				if ok {
					n, err = io.Copy(io.Discard, res.Body)
					res.Body.Close()
					ok = err == nil && res.StatusCode == http.StatusOK
				}
				ms := float64(time.Since(t).Microseconds()) / 1000
				mu.Lock()
				if ok {
					times, size = append(times, ms), n
				} else {
					bad++
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	took := time.Since(start).Seconds()
	if len(times) == 0 {
		fmt.Println(`{"errors":` + strconv.Itoa(bad) + `}`)
		os.Exit(1)
	}
	slices.Sort(times)
	at := func(p float64) float64 { return times[int(p*float64(len(times)-1))] }
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"rps": float64(len(times)) / took, "p50": at(.5), "p95": at(.95), "requests": len(times), "errors": bad, "bytes": size})
}
