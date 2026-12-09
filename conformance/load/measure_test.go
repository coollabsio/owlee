package load

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"text/tabwriter"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

// Linux reports process CPU time in ticks of 1/100 s (USER_HZ) on every architecture Go supports.
const ticksPerSecond = 100

const (
	sampleEvery  = 200 * time.Millisecond
	cpuProfileS  = 5
	drainTimeout = 2 * time.Minute
)

// procSample is one reading of /proc/<pid>.
type procSample struct {
	rssKB, hwmKB int64
	cpuTicks     int64
}

func readProc(pid int) (procSample, error) {
	var out procSample
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return out, err
	}
	for _, line := range strings.Split(string(status), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "VmRSS:":
			out.rssKB, _ = strconv.ParseInt(f[1], 10, 64)
		case "VmHWM:":
			out.hwmKB, _ = strconv.ParseInt(f[1], 10, 64)
		}
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return out, err
	}
	// The command name can hold spaces, so the numbered fields start after its closing parenthesis.
	// utime and stime are fields 14 and 15, which is 11 and 12 after the state field.
	f := strings.Fields(string(stat)[bytes.LastIndexByte(stat, ')')+1:])
	if len(f) < 13 {
		return out, fmt.Errorf("short /proc/%d/stat", pid)
	}
	utime, _ := strconv.ParseInt(f[11], 10, 64)
	stime, _ := strconv.ParseInt(f[12], 10, 64)
	out.cpuTicks = utime + stime
	return out, nil
}

// sampler reads the server's RSS every sampleEvery and keeps the peak since the last mark.
type sampler struct {
	pid    int
	mu     sync.Mutex
	peakKB int64
	stop   chan struct{}
	done   chan struct{}
}

func startSampler(pid int) *sampler {
	s := &sampler{pid: pid, stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(s.done)
		tick := time.NewTicker(sampleEvery)
		defer tick.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-tick.C:
				if p, err := readProc(s.pid); err == nil {
					s.mu.Lock()
					s.peakKB = max(s.peakKB, p.rssKB)
					s.mu.Unlock()
				}
			}
		}
	}()
	return s
}

// mark reads the process now and starts a new peak from that reading.
func (s *sampler) mark(t *testing.T) procSample {
	t.Helper()
	p, err := readProc(s.pid)
	if err != nil {
		t.Fatalf("read /proc of the server: %v", err)
	}
	s.mu.Lock()
	s.peakKB = p.rssKB
	s.mu.Unlock()
	return p
}

func (s *sampler) peak() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.peakKB
}

func (s *sampler) close() {
	close(s.stop)
	<-s.done
}

// request is one HTTP call of a phase. label groups calls in the per-endpoint report.
type request struct {
	label  string
	method string
	path   string
	header map[string]string
	body   []byte
}

// phase sends n requests. build gets the request number and the worker's own generator.
type phase struct {
	name  string
	n     int
	build func(i int, rng *mrand.Rand) request
	// stored counts the rows this phase adds, and want is how many it must add. The count is polled
	// after the last response until it stops growing, so writes the server does later are measured too.
	stored func() int64
	want   int64
}

type endpointResult struct {
	Label    string  `json:"label"`
	Requests int     `json:"requests"`
	Non2xx   int     `json:"non_2xx"`
	P50Ms    float64 `json:"p50_ms"`
	P99Ms    float64 `json:"p99_ms"`
	MaxMs    float64 `json:"max_ms"`
	AvgBytes int64   `json:"avg_response_bytes"`
}

// goHeap is the runtime.MemStats that /debug/pprof/heap?debug=1 prints.
type goHeap struct {
	HeapAllocMB    float64 `json:"heap_alloc_mb"`
	HeapInuseMB    float64 `json:"heap_inuse_mb"`
	HeapSysMB      float64 `json:"heap_sys_mb"`
	HeapReleasedMB float64 `json:"heap_released_mb"`
	SysMB          float64 `json:"sys_mb"`
	TotalAllocMB   float64 `json:"total_alloc_mb"`
	NumGC          int64   `json:"num_gc"`
}

type phaseResult struct {
	Name        string  `json:"name"`
	WallS       float64 `json:"wall_s"`
	DrainS      float64 `json:"drain_s"`
	Requests    int     `json:"requests"`
	ReqPerS     float64 `json:"req_per_s"`
	Non2xx      int     `json:"non_2xx"`
	SentMB      float64 `json:"sent_mb"`
	P50Ms       float64 `json:"p50_ms"`
	P99Ms       float64 `json:"p99_ms"`
	CPUSeconds  float64 `json:"cpu_s"`
	CPUCoresAvg float64 `json:"cpu_cores_avg"`
	RSSStartMB  float64 `json:"rss_start_mb"`
	RSSPeakMB   float64 `json:"rss_peak_mb"`
	RSSEndMB    float64 `json:"rss_end_mb"`
	StoredRows  int64   `json:"stored_rows"`
	WantRows    int64   `json:"want_rows"`
	// The SQLite file and its WAL at the end of the phase. Zero on Postgres.
	DBFileMB float64 `json:"db_file_mb"`
	WALMB    float64 `json:"wal_mb"`
	// The Go heap at the end of the phase, and what the phase allocated. Only with OWLEE_PPROF_LISTEN.
	Heap         *goHeap          `json:"go_heap_end,omitempty"`
	AllocatedMB  float64          `json:"allocated_mb,omitempty"`
	GCs          int64            `json:"gcs,omitempty"`
	Endpoints    []endpointResult `json:"endpoints,omitempty"`
	SampleNon2xx string           `json:"sample_non_2xx,omitempty"`
}

type runner struct {
	t       *testing.T
	s       *harness.Server
	base    string
	workers int
	out     string
	pprof   string // host:port of the server's pprof listener, or empty
	sampler *sampler
	http    *http.Client
	results []phaseResult
}

// restarted follows the server to its new port and process after s.Restart.
func (r *runner) restarted() {
	r.base = r.s.URL
	r.sampler = startSampler(r.s.PID())
	r.t.Cleanup(r.sampler.close)
}

func newRunner(t *testing.T, s *harness.Server, workers int, out, pprof string) *runner {
	transport := &http.Transport{MaxIdleConns: workers * 2, MaxIdleConnsPerHost: workers * 2}
	r := &runner{
		t: t, s: s, base: s.URL, workers: workers, out: out, pprof: pprof,
		sampler: startSampler(s.PID()),
		http: &http.Client{
			Transport: transport,
			Timeout:   5 * time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	t.Cleanup(r.sampler.close)
	return r
}

type call struct {
	label  string
	took   time.Duration
	bytes  int64
	failed bool
}

// send does one request and reads the whole answer. sample is the start of the body.
func (r *runner) send(req request) (status int, size int64, sample string, err error) {
	var body io.Reader
	if req.body != nil {
		body = bytes.NewReader(req.body)
	}
	hr, err := http.NewRequest(req.method, r.base+req.path, body)
	if err != nil {
		return 0, 0, "", err
	}
	for k, v := range req.header {
		hr.Header.Set(k, v)
	}
	resp, err := r.http.Do(hr)
	if err != nil {
		return 0, 0, "", err
	}
	defer resp.Body.Close()
	head := make([]byte, 400)
	n, _ := io.ReadFull(resp.Body, head)
	rest, err := io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, int64(n) + rest, string(head[:n]), err
}

// run sends the phase with r.workers workers and measures the server while it does.
func (r *runner) run(p phase) *phaseResult {
	r.t.Helper()
	var before int64
	if p.stored != nil {
		before = p.stored()
	}
	heapBefore := r.heapStats()
	stopProfile := r.cpuProfile(p.name)
	start := r.sampler.mark(r.t)
	began := time.Now()

	var next, sentBytes atomic.Int64
	var sampleMu sync.Mutex
	sample := ""
	calls := make([][]call, r.workers)
	var wg sync.WaitGroup
	for w := 0; w < r.workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			rng := mrand.New(mrand.NewPCG(uint64(w)+1, uint64(len(p.name))))
			for {
				i := int(next.Add(1)) - 1
				if i >= p.n {
					return
				}
				req := p.build(i, rng)
				sentBytes.Add(int64(len(req.body)))
				sent := time.Now()
				status, size, head, err := r.send(req)
				c := call{label: req.label, took: time.Since(sent), bytes: size, failed: err != nil || status/100 != 2}
				if c.failed {
					sampleMu.Lock()
					if sample == "" {
						sample = fmt.Sprintf("%s %s: status %d: %s", req.method, req.path, status, head)
						if err != nil {
							sample = fmt.Sprintf("%s %s: %v", req.method, req.path, err)
						}
					}
					sampleMu.Unlock()
				}
				calls[w] = append(calls[w], c)
			}
		}(w)
	}
	wg.Wait()
	wall := time.Since(began)

	stored, drain := int64(0), time.Duration(0)
	if p.stored != nil {
		stored, drain = r.drain(p, before)
	}
	end, err := readProc(r.s.PID())
	if err != nil {
		r.t.Fatalf("%s: the server is gone: %v\n%s", p.name, err, r.s.Logs())
	}
	peak := max(r.sampler.peak(), end.rssKB)
	stopProfile()

	var all []call
	for _, c := range calls {
		all = append(all, c...)
	}
	overall := summarize("", all)
	cpu := float64(end.cpuTicks-start.cpuTicks) / ticksPerSecond
	res := phaseResult{
		DBFileMB: fileMB(r.s.DBPath), WALMB: fileMB(r.s.DBPath + "-wal"),
		Name: p.name, WallS: wall.Seconds(), DrainS: drain.Seconds(),
		Requests: overall.Requests, ReqPerS: float64(overall.Requests) / wall.Seconds(),
		Non2xx: overall.Non2xx, SentMB: mb(sentBytes.Load()),
		P50Ms: overall.P50Ms, P99Ms: overall.P99Ms,
		CPUSeconds: cpu, CPUCoresAvg: cpu / (wall + drain).Seconds(),
		RSSStartMB: float64(start.rssKB) / 1024, RSSPeakMB: float64(peak) / 1024, RSSEndMB: float64(end.rssKB) / 1024,
		StoredRows: stored, WantRows: p.want, SampleNon2xx: sample,
	}
	byLabel := map[string][]call{}
	for _, c := range all {
		if c.label != "" {
			byLabel[c.label] = append(byLabel[c.label], c)
		}
	}
	for label, list := range byLabel {
		res.Endpoints = append(res.Endpoints, summarize(label, list))
	}
	sort.Slice(res.Endpoints, func(i, j int) bool { return res.Endpoints[i].P99Ms > res.Endpoints[j].P99Ms })
	if heap := r.heapStats(); heap != nil && heapBefore != nil {
		res.Heap = heap
		res.AllocatedMB = heap.TotalAllocMB - heapBefore.TotalAllocMB
		res.GCs = heap.NumGC - heapBefore.NumGC
	}
	r.saveProfile("heap", p.name)
	r.saveProfile("allocs", p.name)

	if res.Non2xx*100 > res.Requests {
		r.t.Errorf("%s: %d of %d requests were not 2xx, for example %s", p.name, res.Non2xx, res.Requests, sample)
	}
	if p.stored != nil && stored*100 < p.want*99 {
		r.t.Errorf("%s: the server stored %d rows, want %d", p.name, stored, p.want)
	}
	r.results = append(r.results, res)
	r.t.Logf("%-10s %6.1fs  %7d req  %8.0f req/s  cpu %6.1fs  rss peak %6.0f MB", p.name, res.WallS, res.Requests, res.ReqPerS, res.CPUSeconds, res.RSSPeakMB)
	return &r.results[len(r.results)-1]
}

// drain waits until the count of stored rows is the same on three reads in a row.
func (r *runner) drain(p phase, before int64) (int64, time.Duration) {
	began := time.Now()
	last, same := int64(-1), 0
	for time.Since(began) < drainTimeout {
		now := p.stored() - before
		if now >= p.want {
			return now, time.Since(began)
		}
		if now == last {
			same++
			if same == 3 {
				return now, time.Since(began)
			}
		} else {
			last, same = now, 0
		}
		time.Sleep(sampleEvery)
	}
	return last, time.Since(began)
}

func summarize(label string, calls []call) endpointResult {
	out := endpointResult{Label: label, Requests: len(calls)}
	if len(calls) == 0 {
		return out
	}
	took := make([]time.Duration, len(calls))
	var size int64
	for i, c := range calls {
		took[i] = c.took
		size += c.bytes
		if c.failed {
			out.Non2xx++
		}
	}
	sort.Slice(took, func(i, j int) bool { return took[i] < took[j] })
	at := func(p float64) float64 {
		return float64(took[min(len(took)-1, int(p*float64(len(took))))].Microseconds()) / 1000
	}
	out.P50Ms, out.P99Ms, out.MaxMs = at(0.50), at(0.99), at(1)
	out.AvgBytes = size / int64(len(calls))
	return out
}

func mb(bytes int64) float64 { return float64(bytes) / (1 << 20) }

var memStat = regexp.MustCompile(`(?m)^# (HeapAlloc|HeapInuse|HeapSys|HeapReleased|Sys|TotalAlloc|NumGC) = (\d+)$`)

// heapStats reads the runtime's memory statistics from the pprof listener. It returns nil without one.
func (r *runner) heapStats() *goHeap {
	if r.pprof == "" {
		return nil
	}
	data, err := r.fetchProfile("heap?debug=1")
	if err != nil {
		r.t.Logf("heap statistics: %v", err)
		return nil
	}
	out := &goHeap{}
	for _, m := range memStat.FindAllSubmatch(data, -1) {
		v, _ := strconv.ParseInt(string(m[2]), 10, 64)
		switch string(m[1]) {
		case "HeapAlloc":
			out.HeapAllocMB = mb(v)
		case "HeapInuse":
			out.HeapInuseMB = mb(v)
		case "HeapSys":
			out.HeapSysMB = mb(v)
		case "HeapReleased":
			out.HeapReleasedMB = mb(v)
		case "Sys":
			out.SysMB = mb(v)
		case "TotalAlloc":
			out.TotalAllocMB = mb(v)
		case "NumGC":
			out.NumGC = v
		}
	}
	return out
}

func (r *runner) fetchProfile(name string) ([]byte, error) {
	resp, err := r.http.Get("http://" + r.pprof + "/debug/pprof/" + name)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err == nil && resp.StatusCode != 200 {
		err = fmt.Errorf("%s: status %d: %s", name, resp.StatusCode, data)
	}
	return data, err
}

func (r *runner) saveProfile(kind, phase string) {
	if r.pprof == "" {
		return
	}
	data, err := r.fetchProfile(kind)
	if err == nil {
		err = os.WriteFile(filepath.Join(r.out, kind+"-"+phase+".pb.gz"), data, 0o644)
	}
	if err != nil {
		r.t.Logf("%s profile of %s: %v", kind, phase, err)
	}
}

// cpuProfile takes CPU profiles of cpuProfileS seconds, one after the other, until the returned
// function is called. The runtime allows one CPU profile at a time, so the function waits for the
// last one. `go tool pprof` merges the files of a phase when it gets all of them.
func (r *runner) cpuProfile(phase string) (stop func()) {
	if r.pprof == "" {
		return func() {}
	}
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for part := 0; ; part++ {
			select {
			case <-quit:
				return
			default:
			}
			data, err := r.fetchProfile(fmt.Sprintf("profile?seconds=%d", cpuProfileS))
			if err == nil {
				err = os.WriteFile(filepath.Join(r.out, fmt.Sprintf("cpu-%s-%02d.pb.gz", phase, part)), data, 0o644)
			}
			if err != nil {
				r.t.Logf("cpu profile of %s: %v", phase, err)
				return
			}
		}
	}()
	return func() {
		close(quit)
		<-done
	}
}

type report struct {
	Bin         string        `json:"bin"`
	Backend     string        `json:"backend"`
	Scale       int           `json:"scale"`
	Smoke       bool          `json:"smoke,omitempty"`
	Workers     int           `json:"workers"`
	ClientCPUs  int           `json:"client_cpus"`
	DBBytes     int64         `json:"db_bytes"`
	VmHWMMB     float64       `json:"vm_hwm_mb"`
	TotalCPUS   float64       `json:"total_cpu_s"`
	Phases      []phaseResult `json:"phases"`
	ProfilesDir string        `json:"profiles_dir,omitempty"`
}

func (r *runner) table() string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(w, "phase\twall s\tdrain s\treq\treq/s\tnon-2xx\tp50 ms\tp99 ms\tcpu s\tcores\trss start\tpeak\tend MB\theap inuse MB\talloc MB\tGCs\trows\t")
	for _, p := range r.results {
		heap := 0.0
		if p.Heap != nil {
			heap = p.Heap.HeapInuseMB
		}
		fmt.Fprintf(w, "%s\t%.1f\t%.1f\t%d\t%.0f\t%d\t%.1f\t%.1f\t%.1f\t%.2f\t%.0f\t%.0f\t%.0f\t%.0f\t%.0f\t%d\t%d\t\n",
			p.Name, p.WallS, p.DrainS, p.Requests, p.ReqPerS, p.Non2xx, p.P50Ms, p.P99Ms, p.CPUSeconds, p.CPUCoresAvg,
			p.RSSStartMB, p.RSSPeakMB, p.RSSEndMB, heap, p.AllocatedMB, p.GCs, p.StoredRows)
	}
	w.Flush()
	for _, p := range r.results {
		if len(p.Endpoints) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n%s by endpoint, slowest p99 first\n", p.Name)
		w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', tabwriter.AlignRight)
		fmt.Fprintln(w, "endpoint\treq\tnon-2xx\tp50 ms\tp99 ms\tmax ms\tavg bytes\t")
		for _, e := range p.Endpoints {
			fmt.Fprintf(w, "%s\t%d\t%d\t%.1f\t%.1f\t%.1f\t%d\t\n", e.Label, e.Requests, e.Non2xx, e.P50Ms, e.P99Ms, e.MaxMs, e.AvgBytes)
		}
		w.Flush()
	}
	return b.String()
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fileMB is the size of a file in MB, or 0 when it does not exist.
func fileMB(path string) float64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return float64(info.Size()) / (1 << 20)
}
