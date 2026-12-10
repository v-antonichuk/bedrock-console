package source

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Sample is one instant-vector element.
type Sample struct {
	Labels map[string]string
	Value  float64
}

// Point is one value of a range series.
type Point struct {
	T time.Time
	V float64
}

// Series is one range-vector element.
type Series struct {
	Labels map[string]string
	Points []Point
}

// Prometheus queries the host Prometheus HTTP API (ADR 0006 in bedrock).
type Prometheus struct {
	BaseURL string
	Client  *http.Client
}

type promResponse struct {
	Status    string `json:"status"`
	ErrorType string `json:"errorType"`
	Error     string `json:"error"`
	Data      struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string `json:"metric"`
			Value  [2]any            `json:"value"`
			Values [][2]any          `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

// Query runs an instant query.
func (p Prometheus) Query(ctx context.Context, q string) ([]Sample, error) {
	r, err := p.get(ctx, "/api/v1/query", url.Values{"query": {q}})
	if err != nil {
		return nil, err
	}
	samples := make([]Sample, 0, len(r.Data.Result))
	for _, res := range r.Data.Result {
		_, v, err := point(res.Value)
		if err != nil {
			return nil, err
		}
		samples = append(samples, Sample{Labels: res.Metric, Value: v})
	}
	return samples, nil
}

// Range runs a range query.
func (p Prometheus) Range(ctx context.Context, q string, start, end time.Time, step time.Duration) ([]Series, error) {
	r, err := p.get(ctx, "/api/v1/query_range", url.Values{
		"query": {q},
		"start": {strconv.FormatInt(start.Unix(), 10)},
		"end":   {strconv.FormatInt(end.Unix(), 10)},
		"step":  {strconv.Itoa(int(step.Seconds()))},
	})
	if err != nil {
		return nil, err
	}
	series := make([]Series, 0, len(r.Data.Result))
	for _, res := range r.Data.Result {
		s := Series{Labels: res.Metric, Points: make([]Point, 0, len(res.Values))}
		for _, raw := range res.Values {
			t, v, err := point(raw)
			if err != nil {
				return nil, err
			}
			s.Points = append(s.Points, Point{T: t, V: v})
		}
		series = append(series, s)
	}
	return series, nil
}

func (p Prometheus) get(ctx context.Context, path string, q url.Values) (*promResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.BaseURL+path+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	client := p.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("prometheus: %w", err)
	}
	defer resp.Body.Close()
	var r promResponse
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("prometheus: HTTP %d: %w", resp.StatusCode, err)
	}
	if r.Status != "success" {
		return nil, fmt.Errorf("prometheus: %s: %s", r.ErrorType, r.Error)
	}
	return &r, nil
}

func point(raw [2]any) (time.Time, float64, error) {
	ts, ok := raw[0].(float64)
	str, ok2 := raw[1].(string)
	if !ok || !ok2 {
		return time.Time{}, 0, fmt.Errorf("prometheus: malformed sample %v", raw)
	}
	v, err := strconv.ParseFloat(str, 64)
	if err != nil {
		return time.Time{}, 0, fmt.Errorf("prometheus: value %q: %w", str, err)
	}
	return time.Unix(0, int64(ts*1e9)), v, nil
}
