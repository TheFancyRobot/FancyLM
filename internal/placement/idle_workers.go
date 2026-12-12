package placement

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// IdleWorkers asks the owner for idle worker tokens and reclaimable MiB by physical GPU.
func IdleWorkers(ctx context.Context, endpoint string) ([]Resident, error) {
	var workers []Resident
	err := callIdleOwner(ctx, endpoint, nil, &workers)
	return workers, err
}

// EvictIdleWorker asks the owner to recheck the worker's identity and leases before stopping it.
func EvictIdleWorker(ctx context.Context, endpoint, token string) (bool, error) {
	body, err := json.Marshal(map[string]string{"evict": token})
	if err != nil {
		return false, err
	}
	var stopped bool
	err = callIdleOwner(ctx, endpoint, body, &stopped)
	return stopped, err
}

func callIdleOwner(ctx context.Context, endpoint string, body []byte, out any) error {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("idle worker owner returned %s", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}
