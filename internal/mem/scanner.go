package mem

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	scanChunkSize = 2 * 1024 * 1024 // 2 MiB per pread chunk
)

// maxFirstScanMatches guards against OOM on huge games when scanning common values like 0.
var maxFirstScanMatches int64 = 1_500_000

// Match represents a candidate memory address and its observed value.
type Match struct {
	Addr         uint64
	Type         ValueType
	Value        Value
	PrevValue    Value
	Region       string
	Module       string
	ModuleOffset uint64
}

// ScanStep records one iteration in an interactive value hunt.
type ScanStep struct {
	Step      int
	Summary   string
	Count     int
	Truncated bool
	Duration  time.Duration
	Matches   []Match
}

// Scanner holds an attached process session and iterative scan history.
type Scanner struct {
	mu      sync.Mutex
	proc    Process
	pm      *ProcessMem
	history []ScanStep
}

// NewScanner creates an idle Scanner.
func NewScanner() *Scanner {
	return &Scanner{}
}

// Attach opens a target process for scanning and resets any previous scan session.
func (s *Scanner) Attach(proc Process) error {
	pm, err := OpenProcessMem(proc.PID)
	if err != nil {
		return err
	}
	// Verify we can read maps too.
	if _, err := ReadMaps(proc.PID); err != nil {
		pm.Close()
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pm != nil {
		_ = s.pm.Close()
	}
	s.proc = proc
	s.pm = pm
	s.history = nil
	return nil
}

// Detach closes the active process handle and clears session state.
func (s *Scanner) Detach() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pm != nil {
		_ = s.pm.Close()
		s.pm = nil
	}
	s.proc = Process{}
	s.history = nil
}

// Attached reports whether a process is currently attached and returns it.
func (s *Scanner) Attached() (Process, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.proc, s.pm != nil
}

// Reset clears the scan history while staying attached to the same process.
func (s *Scanner) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history = nil
}

// History returns a shallow copy of the scan steps performed so far.
func (s *Scanner) History() []ScanStep {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ScanStep, len(s.history))
	copy(out, s.history)
	return out
}

// CurrentMatches returns the current candidate matches from the latest scan step.
func (s *Scanner) CurrentMatches() []Match {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.history) == 0 {
		return nil
	}
	src := s.history[len(s.history)-1].Matches
	out := make([]Match, len(src))
	copy(out, src)
	return out
}

// Undo pops the latest scan step and restores the previous set of matches.
func (s *Scanner) Undo() (ScanStep, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.history) <= 1 {
		s.history = nil
		return ScanStep{}, false
	}
	s.history = s.history[:len(s.history)-1]
	return s.history[len(s.history)-1], true
}

// FirstScan searches all scannable writable memory regions for input using vt (which may be TypeAuto).
func (s *Scanner) FirstScan(
	ctx context.Context,
	input string,
	vt ValueType,
	aligned bool,
	onProgress func(doneBytes, totalBytes uint64),
) (ScanStep, error) {
	specs, err := ParseTarget(input, vt)
	if err != nil {
		return ScanStep{}, err
	}

	s.mu.Lock()
	pm := s.pm
	pid := s.proc.PID
	s.mu.Unlock()
	if pm == nil {
		return ScanStep{}, errors.New("no process attached")
	}

	startTime := time.Now()
	allMaps, err := ReadMaps(pid)
	if err != nil {
		return ScanStep{}, err
	}
	bases := ModuleBases(allMaps)
	var regions []Region
	var totalBytes uint64
	for _, r := range allMaps {
		if r.IsScannable() {
			regions = append(regions, r)
			totalBytes += r.Size()
		}
	}

	type chunkJob struct {
		region  Region
		start   uint64
		size    int
		overlap int // Extra bytes to read past start+size for unaligned boundary values
	}
	maxOverlap := 0
	if !aligned {
		for _, sp := range specs {
			if ov := sp.Type.Size() - 1; ov > maxOverlap {
				maxOverlap = ov
			}
		}
	}
	var jobs []chunkJob
	for _, r := range regions {
		for addr := r.Start; addr < r.End; addr += scanChunkSize {
			sz := scanChunkSize
			if rem := r.End - addr; rem < uint64(sz) {
				sz = int(rem)
			}
			ov := 0
			if maxOverlap > 0 {
				if tail := r.End - (addr + uint64(sz)); tail > 0 {
					ov = int(min(tail, uint64(maxOverlap)))
				}
			}
			jobs = append(jobs, chunkJob{region: r, start: addr, size: sz, overlap: ov})
		}
	}

	workers := runtime.NumCPU()
	if workers < 1 {
		workers = 1
	}
	if workers > 8 {
		workers = 8
	}

	jobCh := make(chan chunkJob, workers*2)
	var (
		wg         sync.WaitGroup
		resMu      sync.Mutex
		progMu     sync.Mutex
		allMatches []Match
		totalFound atomic.Int64
		doneBytes  atomic.Uint64
		truncated  atomic.Bool
	)

	workerFn := func() {
		defer wg.Done()
		buf := make([]byte, scanChunkSize+8)
		var local []Match

		for job := range jobCh {
			if ctx.Err() != nil {
				return
			}
			if totalFound.Load() >= maxFirstScanMatches {
				truncated.Store(true)
				doneBytes.Add(uint64(job.size))
				continue
			}

			regLabel := job.region.Label()
			regModule := job.region.Module
			var modBase uint64
			if regModule != "" {
				modBase = bases[regModule]
			}

			local = local[:0]
			// Read the chunk resiliently: Wine/Proton mappings can contain
			// occasional guard/uncommitted pages that cause /proc/<pid>/mem
			// to return a short read or EIO. When that happens, step over the
			// faulting 4 KiB page and continue scanning the rest of the chunk.
			chunkLimit := job.start + uint64(job.size)
			readEnd := chunkLimit + uint64(job.overlap)
			curAddr := job.start
			consecutiveFaults := 0
			for curAddr < chunkLimit && ctx.Err() == nil && !truncated.Load() {
				rem := int(readEnd - curAddr)
				n, err := pm.ReadAt(curAddr, buf[:rem])
				if n > 0 {
					consecutiveFaults = 0
					data := buf[:n]
					maxOff := n
					if curAddr+uint64(n) > chunkLimit {
						maxOff = int(chunkLimit - curAddr)
					}
					scanBuffer(data, curAddr, maxOff, specs, aligned, regLabel, regModule, modBase, &local, &totalFound, &truncated)
					curAddr += uint64(maxOff)
				}
				if err != nil || n == 0 {
					// Step past the faulting 4 KiB page.
					nextPage := (curAddr &^ 0xfff) + 0x1000
					if nextPage <= curAddr {
						break
					}
					curAddr = nextPage
					consecutiveFaults++
					if consecutiveFaults >= 32 {
						break
					}
				}
			}
			done := doneBytes.Add(uint64(job.size))
			if onProgress != nil {
				progMu.Lock()
				onProgress(done, totalBytes)
				progMu.Unlock()
			}

			if len(local) > 0 {
				resMu.Lock()
				allMatches = append(allMatches, local...)
				resMu.Unlock()
			}
		}
	}

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go workerFn()
	}

sendLoop:
	for _, job := range jobs {
		select {
		case <-ctx.Done():
			break sendLoop
		case jobCh <- job:
		}
	}
	close(jobCh)
	wg.Wait()

	if ctx.Err() != nil {
		return ScanStep{}, ctx.Err()
	}

	sort.Slice(allMatches, func(i, j int) bool {
		if allMatches[i].Addr != allMatches[j].Addr {
			return allMatches[i].Addr < allMatches[j].Addr
		}
		return allMatches[i].Type < allMatches[j].Type
	})

	step := ScanStep{
		Step:      1,
		Summary:   fmt.Sprintf("Scan #1: %s (%s)", input, vt.String()),
		Count:     len(allMatches),
		Truncated: truncated.Load(),
		Duration:  time.Since(startTime),
		Matches:   allMatches,
	}

	s.mu.Lock()
	if s.pm != pm {
		s.mu.Unlock()
		return ScanStep{}, context.Canceled
	}
	s.history = []ScanStep{step}
	s.mu.Unlock()

	return step, nil
}

// isAllZero reports whether every byte in b is zero, scanning 8 bytes at a time.
func isAllZero(b []byte) bool {
	i := 0
	for ; i+8 <= len(b); i += 8 {
		if binary.LittleEndian.Uint64(b[i:]) != 0 {
			return false
		}
	}
	for ; i < len(b); i++ {
		if b[i] != 0 {
			return false
		}
	}
	return true
}

func appendMatch(
	local *[]Match,
	addr uint64,
	sp TargetSpec,
	raw []byte,
	regLabel, regModule string,
	modBase uint64,
	totalFound *atomic.Int64,
	truncated *atomic.Bool,
) bool {
	val, _ := DecodeValue(raw, sp.Type)
	m := Match{
		Addr:      addr,
		Type:      sp.Type,
		Value:     val,
		PrevValue: val,
		Region:    regLabel,
		Module:    regModule,
	}
	if regModule != "" {
		m.ModuleOffset = addr - modBase
		m.Region = fmt.Sprintf("%s+0x%x", regModule, m.ModuleOffset)
	}
	*local = append(*local, m)
	if totalFound.Add(1) >= maxFirstScanMatches {
		truncated.Store(true)
		return false
	}
	return true
}

// scanBuffer scans one read buffer against specs using SIMD bytes.Index for
// integer targets and zero-page skipping for sparse arenas (common in Proton/Wine).
// Only matches starting at byte offset < maxMatchOff are emitted (allowing extra
// overlap bytes at the end of data to catch unaligned values straddling chunks).
func scanBuffer(
	data []byte,
	baseAddr uint64,
	maxMatchOff int,
	specs []TargetSpec,
	aligned bool,
	regLabel, regModule string,
	modBase uint64,
	local *[]Match,
	totalFound *atomic.Int64,
	truncated *atomic.Bool,
) {
	n := len(data)
	if maxMatchOff > n {
		maxMatchOff = n
	}
	allZero := isAllZero(data)

	for _, sp := range specs {
		if truncated.Load() {
			return
		}
		if allZero && !sp.MatchesZero {
			continue
		}
		sz := sp.Type.Size()
		if n < sz || maxMatchOff <= 0 {
			continue
		}
		limitOff := min(maxMatchOff, n-sz+1)
		step := 1
		if aligned {
			step = sp.Type.Alignment()
		}

		// Integer types: use SIMD-accelerated bytes.Index.
		if !sp.Type.IsFloat() {
			needle := sp.Bytes[:sz]
			pos := 0
			for pos < limitOff {
				idx := bytes.Index(data[pos:], needle)
				if idx < 0 {
					break
				}
				off := pos + idx
				if off >= limitOff {
					break
				}
				addr := baseAddr + uint64(off)
				if !aligned || addr%uint64(step) == 0 {
					if !appendMatch(local, addr, sp, data[off:off+sz], regLabel, regModule, modBase, totalFound, truncated) {
						return
					}
				}
				pos = off + 1
			}
			continue
		}

		// Float types: scan in 4 KiB pages, skipping all-zero pages when !MatchesZero.
		const pageSize = 4096
		startOff := 0
		if aligned {
			if remMod := int(baseAddr % uint64(step)); remMod != 0 {
				startOff = step - remMod
			}
		}
		for pageStart := 0; pageStart < limitOff; pageStart += pageSize {
			pageEnd := min(pageStart+pageSize, limitOff)
			// Include up to sz-1 trailing bytes when testing for all-zero so an
			// unaligned float whose low bytes are 0x00 (e.g. 75.5) straddling a
			// page boundary is never skipped.
			checkEnd := min(pageEnd+sz-1, n)
			if !sp.MatchesZero && isAllZero(data[pageStart:checkEnd]) {
				continue
			}
			scanEnd := pageEnd
			off := pageStart
			if aligned {
				if rem := (off - startOff) % step; rem != 0 {
					if rem < 0 {
						rem += step
					}
					off += step - rem
				}
			}
			if sp.Type == TypeFloat32 {
				for ; off < scanEnd; off += step {
					bits := binary.LittleEndian.Uint32(data[off:])
					if bits == 0 && !sp.MatchesZero {
						continue
					}
					diff := float64(math.Float32frombits(bits)) - sp.Float
					if diff >= -sp.Epsilon && diff <= sp.Epsilon {
						if !appendMatch(local, baseAddr+uint64(off), sp, data[off:off+4], regLabel, regModule, modBase, totalFound, truncated) {
							return
						}
					}
				}
			} else {
				for ; off < scanEnd; off += step {
					bits := binary.LittleEndian.Uint64(data[off:])
					if bits == 0 && !sp.MatchesZero {
						continue
					}
					diff := math.Float64frombits(bits) - sp.Float
					if diff >= -sp.Epsilon && diff <= sp.Epsilon {
						if !appendMatch(local, baseAddr+uint64(off), sp, data[off:off+8], regLabel, regModule, modBase, totalFound, truncated) {
							return
						}
					}
				}
			}
		}
	}
}

// NextScan narrows the existing candidate addresses using mode and optional input.
func (s *Scanner) NextScan(
	ctx context.Context,
	input string,
	mode ScanMode,
	onProgress func(done, total int),
) (ScanStep, error) {
	if mode == ModeExact && strings.TrimSpace(input) == "" {
		return ScanStep{}, errors.New("enter a value to scan for")
	}

	s.mu.Lock()
	pm := s.pm
	if pm == nil {
		s.mu.Unlock()
		return ScanStep{}, errors.New("no process attached")
	}
	if len(s.history) == 0 {
		s.mu.Unlock()
		return ScanStep{}, errors.New("run a First Scan before Next Scan")
	}
	prevStep := s.history[len(s.history)-1]
	candidates := prevStep.Matches
	nextStepNum := prevStep.Step + 1
	s.mu.Unlock()

	// Pre-parse target specs per candidate concrete type if ModeExact.
	specsByType := make(map[ValueType]TargetSpec)
	if mode == ModeExact {
		seen := make(map[ValueType]bool)
		for _, c := range candidates {
			if seen[c.Type] {
				continue
			}
			seen[c.Type] = true
			if sp, err := parseSingleTarget(input, c.Type); err == nil {
				specsByType[c.Type] = sp
			}
		}
		if len(specsByType) == 0 && len(candidates) > 0 {
			return ScanStep{}, fmt.Errorf("value %q is not valid for any remaining candidate type", input)
		}
	}

	startTime := time.Now()
	filtered := make([]Match, 0, min(len(candidates), 1024))

	// Coalesce nearby candidate reads into contiguous batches (up to 64 KiB)
	// so re-scanning tens of thousands of hits completes in milliseconds.
	const maxGap = 4096
	const maxBatch = 64 * 1024
	buf := make([]byte, maxBatch+16)

	i := 0
	for i < len(candidates) {
		if ctx.Err() != nil {
			return ScanStep{}, ctx.Err()
		}
		batchStart := candidates[i].Addr
		batchEnd := batchStart + uint64(candidates[i].Type.Size())
		j := i + 1
		for j < len(candidates) {
			nextAddr := candidates[j].Addr
			nextEnd := nextAddr + uint64(candidates[j].Type.Size())
			if nextAddr < batchStart || nextAddr > batchEnd+maxGap || nextEnd-batchStart > maxBatch {
				break
			}
			if nextEnd > batchEnd {
				batchEnd = nextEnd
			}
			j++
		}

		readLen := int(batchEnd - batchStart)
		n, err := pm.ReadAt(batchStart, buf[:readLen])
		if err == nil && n == readLen {
			for k := i; k < j; k++ {
				c := candidates[k]
				off := int(c.Addr - batchStart)
				sz := c.Type.Size()
				curVal, err := DecodeValue(buf[off:off+sz], c.Type)
				if err != nil {
					continue
				}
				if matchNext(curVal, c.Value, mode, specsByType) {
					c.PrevValue = c.Value
					c.Value = curVal
					filtered = append(filtered, c)
				}
			}
		} else {
			// Fallback to individual reads if a gap between candidates hit an unmapped page.
			var one [8]byte
			for k := i; k < j; k++ {
				c := candidates[k]
				sz := c.Type.Size()
				rn, rerr := pm.ReadAt(c.Addr, one[:sz])
				if rerr != nil || rn < sz {
					continue
				}
				curVal, err := DecodeValue(one[:sz], c.Type)
				if err != nil {
					continue
				}
				if matchNext(curVal, c.Value, mode, specsByType) {
					c.PrevValue = c.Value
					c.Value = curVal
					filtered = append(filtered, c)
				}
			}
		}

		i = j
		if onProgress != nil {
			onProgress(i, len(candidates))
		}
	}

	summary := fmt.Sprintf("Scan #%d: %s", nextStepNum, mode.String())
	if mode == ModeExact {
		summary = fmt.Sprintf("Scan #%d: %s", nextStepNum, input)
	}

	step := ScanStep{
		Step:     nextStepNum,
		Summary:  summary,
		Count:    len(filtered),
		Duration: time.Since(startTime),
		Matches:  filtered,
	}

	s.mu.Lock()
	if s.pm != pm || len(s.history) == 0 || s.history[len(s.history)-1].Step != prevStep.Step {
		s.mu.Unlock()
		return ScanStep{}, context.Canceled
	}
	s.history = append(s.history, step)
	s.mu.Unlock()

	return step, nil
}

func matchNext(cur, prev Value, mode ScanMode, specs map[ValueType]TargetSpec) bool {
	switch mode {
	case ModeExact:
		sp, ok := specs[cur.Type]
		if !ok {
			return false
		}
		return sp.Matches(cur.Bytes())
	case ModeChanged:
		return !cur.Equal(prev)
	case ModeUnchanged:
		return cur.Equal(prev)
	case ModeIncreased:
		cmp, ok := cur.Compare(prev)
		return ok && cmp > 0
	case ModeDecreased:
		cmp, ok := cur.Compare(prev)
		return ok && cmp < 0
	default:
		return false
	}
}

// RefreshMatches reads live RAM values for up to limit current matches and
// returns the updated copies for UI display without modifying the stored scan
// baseline used by NextScan (Increased/Decreased/Changed/Unchanged).
func (s *Scanner) RefreshMatches(limit int) ([]Match, error) {
	s.mu.Lock()
	pm := s.pm
	if pm == nil || len(s.history) == 0 {
		s.mu.Unlock()
		return nil, nil
	}
	step := &s.history[len(s.history)-1]
	n := len(step.Matches)
	if limit > 0 && n > limit {
		n = limit
	}
	subset := make([]Match, n)
	copy(subset, step.Matches[:n])
	s.mu.Unlock()

	var buf [8]byte
	for i := range subset {
		sz := subset[i].Type.Size()
		readN, err := pm.ReadAt(subset[i].Addr, buf[:sz])
		if err != nil || readN < sz {
			continue
		}
		if val, err := DecodeValue(buf[:sz], subset[i].Type); err == nil {
			subset[i].Value = val
		}
	}

	return subset, nil
}

// ReadValue reads a single typed value from the attached process.
func (s *Scanner) ReadValue(addr uint64, vt ValueType) (Value, error) {
	s.mu.Lock()
	pm := s.pm
	s.mu.Unlock()
	if pm == nil {
		return Value{}, errors.New("no process attached")
	}
	sz := vt.Size()
	if sz == 0 {
		return Value{}, fmt.Errorf("type %s is not readable directly", vt)
	}
	var buf [8]byte
	n, err := pm.ReadAt(addr, buf[:sz])
	if err != nil {
		return Value{}, fmt.Errorf("read 0x%x: %w", addr, err)
	}
	if n < sz {
		return Value{}, fmt.Errorf("read 0x%x: short read (%d/%d bytes)", addr, n, sz)
	}
	return DecodeValue(buf[:sz], vt)
}

// WriteValue encodes input as vt and writes it into the attached process's RAM at addr.
func (s *Scanner) WriteValue(addr uint64, vt ValueType, input string) (Value, error) {
	val, err := EncodeValue(input, vt)
	if err != nil {
		return Value{}, err
	}
	s.mu.Lock()
	pm := s.pm
	s.mu.Unlock()
	if pm == nil {
		return Value{}, errors.New("no process attached")
	}
	if err := pm.WriteAt(addr, val.Bytes()); err != nil {
		return Value{}, err
	}
	// Keep the latest scan step synchronized with values written via Corruptor.
	s.mu.Lock()
	if s.pm == pm && len(s.history) > 0 {
		cur := s.history[len(s.history)-1].Matches
		for i := range cur {
			if cur[i].Addr == addr && cur[i].Type == vt {
				cur[i].PrevValue = cur[i].Value
				cur[i].Value = val
			}
		}
	}
	s.mu.Unlock()
	return val, nil
}

// DescribeAttachedAddress resolves region/module info for an address in the attached process.
func (s *Scanner) DescribeAttachedAddress(addr uint64) (label, module string, offset uint64) {
	s.mu.Lock()
	pid := s.proc.PID
	attached := s.pm != nil
	s.mu.Unlock()
	if !attached {
		return "[unknown]", "", 0
	}
	regions, err := ReadMaps(pid)
	if err != nil {
		return "[unknown]", "", 0
	}
	return DescribeAddress(regions, ModuleBases(regions), addr)
}
