package telemetry

import (
	"cmp"
	"log/slog"
	"math"
	"slices"
	"strings"

	dto "github.com/prometheus/client_model/go"
)

// Sample is a series of a metric, as the administration shows it. A histogram and a summary have
// a count and a sum instead of a value.
type Sample struct {
	Name   string            `json:"name"`
	Type   string            `json:"type"`
	Help   string            `json:"help"`
	Labels map[string]string `json:"labels"`
	Value  *float64          `json:"value"`
	Count  *uint64           `json:"count"`
	Sum    *float64          `json:"sum"`
}

// LabelValue is a label with one of its values, and how many series have it.
type LabelValue struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Series int    `json:"series"`
}

// Samples are the metrics of the Prometheus page now, by name.
func (t *Telemetry) Samples() ([]Sample, error) {
	// like the page: a series that can't be served doesn't hide the others
	families, err := t.registry.Gather()
	if err != nil {
		if len(families) == 0 {
			return nil, err
		}
		slog.Error("metrics left out", "error", err)
	}
	return samples(families), nil
}

func samples(families []*dto.MetricFamily) []Sample {
	out := []Sample{}
	for _, f := range families {
		for _, m := range f.GetMetric() {
			s := Sample{Name: f.GetName(), Type: strings.ToLower(f.GetType().String()), Help: f.GetHelp(), Labels: map[string]string{}}
			for _, l := range m.GetLabel() {
				s.Labels[l.GetName()] = l.GetValue()
			}
			switch f.GetType() {
			case dto.MetricType_COUNTER:
				s.Value = number(m.GetCounter().GetValue())
			case dto.MetricType_GAUGE:
				s.Value = number(m.GetGauge().GetValue())
			case dto.MetricType_SUMMARY:
				n := m.GetSummary().GetSampleCount()
				s.Count, s.Sum = &n, number(m.GetSummary().GetSampleSum())
			case dto.MetricType_HISTOGRAM, dto.MetricType_GAUGE_HISTOGRAM:
				n := m.GetHistogram().GetSampleCount()
				s.Count, s.Sum = &n, number(m.GetHistogram().GetSampleSum())
			default:
				s.Value = number(m.GetUntyped().GetValue())
			}
			out = append(out, s)
		}
	}
	return out
}

// number leaves out what JSON can't write.
func number(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

// Match keeps the series whose name or description has a text, and which have the labels, written
// name=value: one of the values when a label is there several times.
func Match(list []Sample, search string, labels []string) []Sample {
	wanted := map[string][]string{}
	for _, l := range labels {
		name, value, _ := strings.Cut(l, "=")
		wanted[name] = append(wanted[name], value)
	}
	search = strings.ToLower(strings.TrimSpace(search))
	out := []Sample{}
next:
	for _, s := range list {
		if !strings.Contains(strings.ToLower(s.Name+" "+s.Help), search) {
			continue
		}
		for name, values := range wanted {
			if v, ok := s.Labels[name]; !ok || !slices.Contains(values, v) {
				continue next
			}
		}
		out = append(out, s)
	}
	return out
}

// LabelValues are the labels of some series, those whose name=value has a text.
func LabelValues(list []Sample, search string) []LabelValue {
	type key struct{ name, value string }
	count := map[key]int{}
	for _, s := range list {
		for name, value := range s.Labels {
			count[key{name, value}]++
		}
	}
	search = strings.ToLower(strings.TrimSpace(search))
	out := []LabelValue{}
	for k, n := range count {
		if strings.Contains(strings.ToLower(k.name+"="+k.value), search) {
			out = append(out, LabelValue{k.name, k.value, n})
		}
	}
	slices.SortFunc(out, func(a, b LabelValue) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Value, b.Value)) })
	return out
}
