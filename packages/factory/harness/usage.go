package harness

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
)

// Usage is the model use pi reported in its transcript, summed over a
// stage's assistant messages. Cost is in US dollars at the prices in pi's
// models.json (PiModel), which match litellm's for the factory's aliases.
type Usage struct {
	Messages   int     `json:"messages"`
	Input      int64   `json:"input"`
	Output     int64   `json:"output"`
	CacheRead  int64   `json:"cacheRead"`
	CacheWrite int64   `json:"cacheWrite"`
	Total      int64   `json:"totalTokens"`
	Cost       float64 `json:"cost"`
}

// SumUsage reads pi's --mode json transcript: one event per line, each
// assistant message's usage on its message_end event. Lines that are not
// such events are skipped.
func SumUsage(r io.Reader) (Usage, error) {
	var u Usage
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
	for sc.Scan() {
		var ev struct {
			Type    string `json:"type"`
			Message struct {
				Role  string `json:"role"`
				Usage *struct {
					Input      int64 `json:"input"`
					Output     int64 `json:"output"`
					CacheRead  int64 `json:"cacheRead"`
					CacheWrite int64 `json:"cacheWrite"`
					Total      int64 `json:"totalTokens"`
					Cost       struct {
						Total float64 `json:"total"`
					} `json:"cost"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil || ev.Type != "message_end" || ev.Message.Role != "assistant" || ev.Message.Usage == nil {
			continue
		}
		m := ev.Message.Usage
		u.Messages++
		u.Input += m.Input
		u.Output += m.Output
		u.CacheRead += m.CacheRead
		u.CacheWrite += m.CacheWrite
		u.Total += m.Total
		u.Cost += m.Cost.Total
	}
	return u, sc.Err()
}

// SumUsageFile is SumUsage of a transcript file.
func SumUsageFile(path string) (Usage, error) {
	f, err := os.Open(path)
	if err != nil {
		return Usage{}, err
	}
	defer f.Close()
	return SumUsage(f)
}
