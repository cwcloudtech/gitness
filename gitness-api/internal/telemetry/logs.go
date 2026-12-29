package telemetry

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
)

// fanout gives each record to all of its handlers.
type fanout []slog.Handler

func (f fanout) Enabled(ctx context.Context, level slog.Level) bool {
	return slices.ContainsFunc(f, func(h slog.Handler) bool { return h.Enabled(ctx, level) })
}

func (f fanout) Handle(ctx context.Context, r slog.Record) error {
	for _, h := range f {
		if h.Enabled(ctx, r.Level) {
			if err := h.Handle(ctx, r.Clone()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f fanout) each(change func(slog.Handler) slog.Handler) slog.Handler {
	next := make(fanout, len(f))
	for i, h := range f {
		next[i] = change(h)
	}
	return next
}

func (f fanout) WithAttrs(attrs []slog.Attr) slog.Handler {
	return f.each(func(h slog.Handler) slog.Handler { return h.WithAttrs(attrs) })
}

func (f fanout) WithGroup(name string) slog.Handler {
	return f.each(func(h slog.Handler) slog.Handler { return h.WithGroup(name) })
}

// bridge writes the records to the OpenTelemetry logs, with the level of the standard output.
type bridge struct {
	logger otellog.Logger
	level  slog.Handler
	attrs  []slog.Attr
}

func (b *bridge) Enabled(ctx context.Context, level slog.Level) bool {
	return b.level.Enabled(ctx, level)
}

func (b *bridge) Handle(ctx context.Context, r slog.Record) error {
	var rec otellog.Record
	rec.SetTimestamp(r.Time)
	rec.SetBody(attribute.StringValue(r.Message))
	rec.SetSeverity(severity(r.Level))
	rec.SetSeverityText(r.Level.String())
	add := func(a slog.Attr) bool {
		rec.AddAttributes(attribute.KeyValue{Key: attribute.Key(a.Key), Value: value(a.Value.Resolve())})
		return true
	}
	for _, a := range b.attrs {
		add(a)
	}
	r.Attrs(add)
	b.logger.Emit(ctx, rec)
	return nil
}

func (b *bridge) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &bridge{b.logger, b.level, slices.Concat(b.attrs, attrs)}
}

func (b *bridge) WithGroup(string) slog.Handler { return b }

func severity(level slog.Level) otellog.Severity {
	switch {
	case level >= slog.LevelError:
		return otellog.SeverityError
	case level >= slog.LevelWarn:
		return otellog.SeverityWarn
	case level >= slog.LevelInfo:
		return otellog.SeverityInfo
	}
	return otellog.SeverityDebug
}

func value(v slog.Value) attribute.Value {
	switch v.Kind() {
	case slog.KindBool:
		return attribute.BoolValue(v.Bool())
	case slog.KindInt64:
		return attribute.Int64Value(v.Int64())
	case slog.KindFloat64:
		return attribute.Float64Value(v.Float64())
	case slog.KindTime:
		return attribute.StringValue(v.Time().Format(time.RFC3339Nano))
	}
	// a path may have bytes which aren't UTF-8: the whole batch would be refused
	return attribute.StringValue(strings.ToValidUTF8(v.String(), "\uFFFD"))
}
