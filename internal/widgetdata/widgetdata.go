// Package widgetdata provides bounded, read-only JSON adapters for reference widgets.
package widgetdata

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const maxCommandBytes = 128 << 10

type cappedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.limit {
		return 0, errors.New("command output exceeded limit")
	}
	return b.Buffer.Write(p)
}
func command(ctx context.Context, name string, args ...string) ([]byte, error) {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	run := exec.CommandContext(c, name, args...)
	out := &cappedBuffer{limit: maxCommandBytes}
	run.Stdout = out
	run.Stderr = io.Discard
	if err := run.Run(); err != nil {
		return nil, fmt.Errorf("%s failed: %w", name, err)
	}
	return out.Bytes(), nil
}
func jsonResult(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(b) > 32<<10 {
		return nil, errors.New("widget result exceeded 32 KiB")
	}
	return b, nil
}
func timestamp() string { return time.Now().UTC().Format(time.RFC3339Nano) }
func nullableNumber(s string) any {
	s = strings.TrimSpace(strings.TrimSuffix(s, "%"))
	if s == "" || strings.EqualFold(s, "N/A") {
		return nil
	}
	n, e := strconv.ParseFloat(s, 64)
	if e != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return nil
	}
	return n
}
func fraction(s string) any {
	n := nullableNumber(s)
	if v, ok := n.(float64); ok && v >= 0 && v <= 100 {
		return v / 100
	}
	return nil
}
func integer(s string) any {
	n, e := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if e != nil || n < 0 {
		return nil
	}
	return n
}
func sanitize(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' && r != ' ' {
			return ' '
		}
		return r
	}, s))
	if len(s) > 256 {
		return s[:256]
	}
	return s
}

// Collect returns one JSON object with an observation timestamp. Missing data is null.
func Collect(ctx context.Context, kind string, args ...string) ([]byte, error) {
	switch kind {
	case "system":
		return jsonResult(collectSystem(ctx))
	case "gpu":
		return jsonResult(collectGPU(ctx))
	case "containers":
		return jsonResult(collectContainers(ctx))
	case "mpris":
		preferred := ""
		if len(args) > 0 {
			preferred = args[0]
		}
		return jsonResult(collectMPRIS(ctx, preferred))
	case "audio-outputs":
		return jsonResult(collectAudio(ctx, false))
	case "audio-streams":
		return jsonResult(collectAudio(ctx, true))
	case "audio-get-volume":
		if len(args) != 1 {
			return nil, errors.New("sink required")
		}
		return audioVolume(ctx, args[0])
	case "audio-set-volume":
		if len(args) != 2 {
			return nil, errors.New("sink and volume required")
		}
		return audioSetVolume(ctx, args[0], args[1])
	case "audio-set-default":
		if len(args) != 1 {
			return nil, errors.New("sink required")
		}
		return audioSetDefault(ctx, args[0])
	case "audio-move-stream":
		if len(args) != 2 {
			return nil, errors.New("stream and sink required")
		}
		return audioMoveStream(ctx, args[0], args[1])
	case "mpris-control":
		if len(args) != 2 {
			return nil, errors.New("player and action required")
		}
		return mprisControl(ctx, args[0], args[1])
	default:
		return nil, fmt.Errorf("unknown widget-data kind %q", kind)
	}
}

type cpuTicks struct{ busy, total uint64 }

func parseCPU(raw []byte) (cpuTicks, bool) {
	fields := strings.Fields(strings.SplitN(string(raw), "\n", 2)[0])
	if len(fields) < 5 || fields[0] != "cpu" {
		return cpuTicks{}, false
	}
	var ticks cpuTicks
	for i, s := range fields[1:] {
		n, e := strconv.ParseUint(s, 10, 64)
		if e != nil {
			return cpuTicks{}, false
		}
		// guest and guest_nice are already included in user and nice.
		if i == 8 || i == 9 {
			continue
		}
		ticks.total += n
		if i != 3 && i != 4 {
			ticks.busy += n
		}
	}
	return ticks, true
}
func collectSystem(ctx context.Context) map[string]any {
	out := map[string]any{"timestamp": timestamp(), "os": runtime.GOOS, "cpu_cores": runtime.NumCPU(), "cpu_usage": nil, "memory_total_bytes": nil, "memory_used_bytes": nil, "memory_usage": nil, "disk_total_bytes": nil, "disk_used_bytes": nil, "disk_usage": nil}
	first, e1 := os.ReadFile("/proc/stat")
	if e1 == nil {
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
		second, e2 := os.ReadFile("/proc/stat")
		a, ok1 := parseCPU(first)
		b, ok2 := parseCPU(second)
		if e2 == nil && ok1 && ok2 && b.total > a.total && b.busy >= a.busy {
			out["cpu_usage"] = float64(b.busy-a.busy) / float64(b.total-a.total)
		}
	}
	if raw, e := os.ReadFile("/proc/meminfo"); e == nil {
		values := map[string]int64{}
		for _, line := range strings.Split(string(raw), "\n") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				n, e := strconv.ParseInt(f[1], 10, 64)
				if e == nil {
					values[strings.TrimSuffix(f[0], ":")] = n * 1024
				}
			}
		}
		total, avail := values["MemTotal"], values["MemAvailable"]
		if total > 0 && avail >= 0 && avail <= total {
			out["memory_total_bytes"] = total
			out["memory_used_bytes"] = total - avail
			out["memory_usage"] = float64(total-avail) / float64(total)
		}
	}
	if raw, e := command(ctx, "df", "-B1", "--output=size,used,avail", "/"); e == nil {
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if len(lines) > 1 {
			f := strings.Fields(lines[1])
			if len(f) >= 2 {
				total, et := strconv.ParseInt(f[0], 10, 64)
				used, eu := strconv.ParseInt(f[1], 10, 64)
				if et == nil && eu == nil && total > 0 && used >= 0 && used <= total {
					out["disk_total_bytes"] = total
					out["disk_used_bytes"] = used
					out["disk_usage"] = float64(used) / float64(total)
				}
			}
		}
	}
	return out
}
func parseNvidiaCSV(raw []byte) []map[string]any {
	rows, e := csv.NewReader(bytes.NewReader(raw)).ReadAll()
	if e != nil {
		return nil
	}
	out := []map[string]any{}
	for _, row := range rows {
		if len(row) < 8 || len(out) >= 16 {
			continue
		}
		for i := range row {
			row[i] = strings.TrimSpace(row[i])
		}
		used, total := nullableNumber(row[4]), nullableNumber(row[5])
		var usedBytes, totalBytes any
		if n, ok := used.(float64); ok {
			usedBytes = int64(n * 1048576)
		}
		if n, ok := total.(float64); ok {
			totalBytes = int64(n * 1048576)
		}
		out = append(out, map[string]any{"id": row[1], "vendor": "NVIDIA", "name": sanitize(row[2]), "utilization": fraction(row[3]), "memory_used_bytes": usedBytes, "memory_total_bytes": totalBytes, "temperature_c": nullableNumber(row[6]), "power_w": nullableNumber(row[7])})
	}
	return out
}
func readNumber(path string) any {
	raw, e := os.ReadFile(path)
	if e != nil {
		return nil
	}
	return integer(string(raw))
}
func amdDevices() []map[string]any {
	paths, _ := filepath.Glob("/sys/class/drm/card*/device")
	out := []map[string]any{}
	for _, path := range paths {
		if len(out) >= 16 {
			break
		}
		vendor, e := os.ReadFile(filepath.Join(path, "vendor"))
		if e != nil || strings.TrimSpace(string(vendor)) != "0x1002" {
			continue
		}
		name := filepath.Base(filepath.Dir(path))
		used, total := readNumber(filepath.Join(path, "mem_info_vram_used")), readNumber(filepath.Join(path, "mem_info_vram_total"))
		util := readNumber(filepath.Join(path, "gpu_busy_percent"))
		var usage any
		if n, ok := util.(int64); ok && n <= 100 {
			usage = float64(n) / 100
		}
		var temp, power any
		hw, _ := filepath.Glob(filepath.Join(path, "hwmon", "hwmon*"))
		if len(hw) > 0 {
			if n, ok := readNumber(filepath.Join(hw[0], "temp1_input")).(int64); ok {
				temp = float64(n) / 1000
			}
			if n, ok := readNumber(filepath.Join(hw[0], "power1_average")).(int64); ok {
				power = float64(n) / 1000000
			}
		}
		out = append(out, map[string]any{"id": name, "vendor": "AMD", "name": name, "utilization": usage, "memory_used_bytes": used, "memory_total_bytes": total, "temperature_c": temp, "power_w": power})
	}
	return out
}
func intelDevices() []map[string]any {
	paths, _ := filepath.Glob("/sys/class/drm/card*/device")
	out := []map[string]any{}
	for _, path := range paths {
		if len(out) >= 16 {
			break
		}
		vendor, err := os.ReadFile(filepath.Join(path, "vendor"))
		if err != nil || strings.TrimSpace(string(vendor)) != "0x8086" {
			continue
		}
		name := filepath.Base(filepath.Dir(path))
		out = append(out, map[string]any{"id": name, "vendor": "Intel", "name": name, "utilization": nil, "memory_used_bytes": nil, "memory_total_bytes": nil, "temperature_c": nil, "power_w": nil})
	}
	return out
}
func collectGPU(ctx context.Context) map[string]any {
	gpus := []map[string]any{}
	if raw, e := command(ctx, "nvidia-smi", "--query-gpu=index,uuid,name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw", "--format=csv,noheader,nounits"); e == nil {
		gpus = append(gpus, parseNvidiaCSV(raw)...)
	}
	gpus = append(gpus, amdDevices()...)
	gpus = append(gpus, intelDevices()...)
	if len(gpus) > 16 {
		gpus = gpus[:16]
	}
	return map[string]any{"timestamp": timestamp(), "available": len(gpus) > 0, "gpus": gpus}
}
func parseJSONLines(raw []byte, limit int) []map[string]any {
	out := []map[string]any{}
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		if len(out) >= limit {
			break
		}
		var item map[string]any
		if len(line) > 0 && json.Unmarshal(line, &item) == nil {
			out = append(out, item)
		}
	}
	return out
}
func collectContainers(ctx context.Context) map[string]any {
	items := []map[string]any{}
	raw, e := command(ctx, "docker", "ps", "--no-trunc", "--format", "{{json .}}")
	if e != nil {
		return map[string]any{"timestamp": timestamp(), "available": false, "containers": items}
	}
	for _, item := range parseJSONLines(raw, 50) {
		items = append(items, map[string]any{"id": sanitize(fmt.Sprint(item["ID"])), "name": sanitize(fmt.Sprint(item["Names"])), "image": sanitize(fmt.Sprint(item["Image"])), "status": sanitize(fmt.Sprint(item["Status"])), "cpu_percent": nil, "memory": nil})
	}
	stats, e := command(ctx, "docker", "stats", "--no-stream", "--format", "{{json .}}")
	if e == nil {
		byName := map[string]map[string]any{}
		for _, item := range items {
			byName[fmt.Sprint(item["name"])] = item
		}
		for _, stat := range parseJSONLines(stats, 50) {
			if item := byName[fmt.Sprint(stat["Name"])]; item != nil {
				item["cpu_percent"] = nullableNumber(fmt.Sprint(stat["CPUPerc"]))
				item["memory"] = sanitize(fmt.Sprint(stat["MemUsage"]))
			}
		}
	}
	return map[string]any{"timestamp": timestamp(), "available": true, "containers": items}
}

var audioPercent = regexp.MustCompile(`^([0-9]{1,3})%$`)

func percent(raw string) (int, bool) {
	m := audioPercent.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) < 2 {
		return 0, false
	}
	n, e := strconv.Atoi(m[1])
	return n, e == nil && n >= 0 && n <= 150
}

type pulseSink struct {
	Index       int    `json:"index"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Volume      map[string]struct {
		ValuePercent string `json:"value_percent"`
	} `json:"volume"`
}
type pulseStream struct {
	Index      int               `json:"index"`
	Sink       int               `json:"sink"`
	Properties map[string]string `json:"properties"`
}

func sinks(ctx context.Context) ([]pulseSink, error) {
	raw, e := command(ctx, "pactl", "-f", "json", "list", "sinks")
	if e != nil {
		return nil, e
	}
	var x []pulseSink
	e = json.Unmarshal(raw, &x)
	if len(x) > 100 {
		x = x[:100]
	}
	return x, e
}
func streams(ctx context.Context) ([]pulseStream, error) {
	raw, e := command(ctx, "pactl", "-f", "json", "list", "sink-inputs")
	if e != nil {
		return nil, e
	}
	var x []pulseStream
	e = json.Unmarshal(raw, &x)
	if len(x) > 100 {
		x = x[:100]
	}
	return x, e
}
func sinkByID(ctx context.Context, id string) (pulseSink, error) {
	all, e := sinks(ctx)
	if e != nil {
		return pulseSink{}, e
	}
	for _, s := range all {
		if strconv.Itoa(s.Index) == id {
			return s, nil
		}
	}
	return pulseSink{}, errors.New("sink is unavailable")
}
func sinkPercent(s pulseSink) (int, bool) {
	max := 0
	found := false
	for _, ch := range s.Volume {
		if n, ok := percent(ch.ValuePercent); ok {
			if n > max {
				max = n
			}
			found = true
		} else {
			return 0, false
		}
	}
	return max, found
}
func collectAudio(ctx context.Context, streamMode bool) map[string]any {
	out := map[string]any{"timestamp": timestamp(), "available": false, "items": []map[string]any{}}
	items := []map[string]any{}
	if streamMode {
		x, e := streams(ctx)
		if e != nil {
			return out
		}
		for _, s := range x {
			items = append(items, map[string]any{"id": strconv.Itoa(s.Index), "name": sanitize(s.Properties["application.name"]), "sink": strconv.Itoa(s.Sink)})
		}
	} else {
		x, e := sinks(ctx)
		if e != nil {
			return out
		}
		for _, s := range x {
			n, ok := sinkPercent(s)
			var volume any
			if ok {
				volume = float64(n) / 100
			}
			items = append(items, map[string]any{"id": strconv.Itoa(s.Index), "name": sanitize(s.Description), "technical_name": sanitize(s.Name), "volume": volume, "airplay": strings.HasPrefix(s.Name, "raop_sink.")})
		}
	}
	out["available"] = true
	out["items"] = items
	return out
}
func audioVolume(ctx context.Context, id string) ([]byte, error) {
	s, e := sinkByID(ctx, id)
	if e != nil {
		return nil, e
	}
	n, ok := sinkPercent(s)
	if !ok {
		return nil, errors.New("sink volume unavailable")
	}
	return []byte(fmt.Sprintf("%d%%", n)), nil
}
func audioSetVolume(ctx context.Context, id, vol string) ([]byte, error) {
	s, e := sinkByID(ctx, id)
	if e != nil {
		return nil, e
	}
	n, ok := percent(vol)
	if !ok || n > 100 {
		return nil, errors.New("invalid volume")
	}
	_, e = command(ctx, "pactl", "set-sink-volume", s.Name, fmt.Sprintf("%d%%", n))
	if e != nil {
		return nil, e
	}
	return []byte("ok"), nil
}
func guardSink(ctx context.Context, id string) (pulseSink, error) {
	s, e := sinkByID(ctx, id)
	if e != nil {
		return s, e
	}
	n, ok := sinkPercent(s)
	if !ok {
		return s, errors.New("sink volume unavailable")
	}
	if n <= 15 {
		return s, nil
	}
	if _, e = audioSetVolume(ctx, id, "15%"); e != nil {
		return s, e
	}
	s, e = sinkByID(ctx, id)
	if e != nil {
		return s, e
	}
	n, ok = sinkPercent(s)
	if !ok || n > 15 {
		return s, errors.New("sink volume guard failed")
	}
	return s, nil
}
func audioSetDefault(ctx context.Context, id string) ([]byte, error) {
	s, e := guardSink(ctx, id)
	if e != nil {
		return nil, e
	}
	_, e = command(ctx, "pactl", "set-default-sink", s.Name)
	if e != nil {
		return nil, e
	}
	return []byte("ok"), nil
}
func audioMoveStream(ctx context.Context, streamID, sinkID string) ([]byte, error) {
	s, e := guardSink(ctx, sinkID)
	if e != nil {
		return nil, e
	}
	all, e := streams(ctx)
	if e != nil {
		return nil, e
	}
	found := false
	for _, stream := range all {
		if strconv.Itoa(stream.Index) == streamID {
			found = true
			break
		}
	}
	if !found {
		return nil, errors.New("stream is unavailable")
	}
	_, e = command(ctx, "pactl", "move-sink-input", streamID, s.Name)
	if e != nil {
		return nil, e
	}
	return []byte("ok"), nil
}
func collectMPRIS(ctx context.Context, preferred string) map[string]any {
	out := map[string]any{"timestamp": timestamp(), "available": false, "player": nil, "title": nil, "artist": nil, "album": nil, "state": nil, "elapsed_seconds": nil, "duration_seconds": nil, "can_play": false, "can_pause": false, "can_next": false, "can_previous": false}
	raw, e := command(ctx, "playerctl", "-l")
	if e != nil {
		return out
	}
	players := strings.Fields(string(raw))
	if len(players) == 0 {
		return out
	}
	player := players[0]
	if preferred != "" {
		found := false
		for _, candidate := range players {
			if candidate == preferred {
				player = candidate
				found = true
				break
			}
		}
		if !found {
			return out
		}
	}
	out["available"] = true
	out["player"] = player
	if state, e := command(ctx, "playerctl", "-p", player, "status"); e == nil {
		out["state"] = strings.ToLower(sanitize(string(state)))
	}
	if meta, e := command(ctx, "playerctl", "-p", player, "metadata", "--format", "{{title}}\t{{artist}}\t{{album}}\t{{mpris:length}}"); e == nil {
		parts := strings.Split(strings.TrimSpace(string(meta)), "\t")
		if len(parts) >= 4 {
			out["title"] = sanitize(parts[0])
			out["artist"] = sanitize(parts[1])
			out["album"] = sanitize(parts[2])
			if n, e := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64); e == nil && n >= 0 {
				out["duration_seconds"] = n / 1000000
			}
		}
	}
	if pos, e := command(ctx, "playerctl", "-p", player, "position"); e == nil {
		if n, e := strconv.ParseFloat(strings.TrimSpace(string(pos)), 64); e == nil && n >= 0 {
			out["elapsed_seconds"] = n
		}
	}
	for prop, key := range map[string]string{"CanPlay": "can_play", "CanPause": "can_pause", "CanGoNext": "can_next", "CanGoPrevious": "can_previous"} {
		out[key] = mprisCapability(ctx, player, prop)
	}
	return out
}
func mprisCapability(ctx context.Context, player, prop string) bool {
	if !regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`).MatchString(player) {
		return false
	}
	raw, e := command(ctx, "busctl", "--user", "get-property", "org.mpris.MediaPlayer2."+player, "/org/mpris/MediaPlayer2", "org.mpris.MediaPlayer2.Player", prop)
	return e == nil && strings.HasSuffix(strings.TrimSpace(string(raw)), "true")
}
func mprisControl(ctx context.Context, player, action string) ([]byte, error) {
	if !regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`).MatchString(player) {
		return nil, errors.New("invalid player")
	}
	prop := map[string]string{"play": "CanPlay", "pause": "CanPause", "next": "CanGoNext", "previous": "CanGoPrevious"}[action]
	if prop == "" {
		return nil, errors.New("unsupported player action")
	}
	raw, e := command(ctx, "playerctl", "-l")
	if e != nil {
		return nil, e
	}
	found := false
	for _, name := range strings.Fields(string(raw)) {
		if name == player {
			found = true
			break
		}
	}
	if !found {
		return nil, errors.New("player is unavailable")
	}
	if !mprisCapability(ctx, player, prop) {
		return nil, errors.New("player does not support this control")
	}
	_, e = command(ctx, "playerctl", "-p", player, action)
	if e != nil {
		return nil, e
	}
	return []byte("ok"), nil
}
