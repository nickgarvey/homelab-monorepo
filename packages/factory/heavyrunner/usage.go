package heavyrunner

import (
	"bufio"
	"encoding/json"
	"os"
)

// Usage is the model use pi reported in its transcript, summed over the
// attempt's assistant messages.
type Usage struct {
	Messages   int     `json:"messages"`
	Input      int64   `json:"input"`
	Output     int64   `json:"output"`
	CacheRead  int64   `json:"cacheRead"`
	CacheWrite int64   `json:"cacheWrite"`
	Total      int64   `json:"totalTokens"`
	Cost       float64 `json:"cost"`
}

// sumUsage reads pi's --mode json transcript: one event per line, each
// assistant message's usage on its message_end event. Lines that are not
// such events are skipped.
func sumUsage(path string) (Usage, error) {
	f, err := os.Open(path)
	if err != nil {
		return Usage{}, err
	}
	defer f.Close()
	var u Usage
	sc := bufio.NewScanner(f)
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
