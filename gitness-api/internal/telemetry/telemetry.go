// Package telemetry exports the traces, the metrics and the logs over OTLP when an endpoint is
// set, and always serves the metrics to Prometheus.
package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const service = "gitness-api"

// Telemetry is what the API plugs into its router.
type Telemetry struct {
	// Metrics is the Prometheus page.
	Metrics  http.Handler
	registry *prometheus.Registry
	shutdown []func(context.Context) error
	requests metric.Int64Counter
	duration metric.Float64Histogram
	tokens   metric.Int64Counter
}

type exporters struct {
	traces  sdktrace.SpanExporter
	metrics sdkmetric.Exporter
	logs    sdklog.Exporter
}

// Start prepares the exports. endpoint is a host:port, or an address whose scheme tells
// whether TLS is used; proto is otlp/grpc or otlp/http.
func Start(ctx context.Context, endpoint, proto, version string) (*Telemetry, error) {
	res := resource.NewSchemaless(attribute.String("service.name", service), attribute.String("service.version", version))
	registry := prometheus.NewRegistry()
	registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	reader, err := otelprom.New(otelprom.WithRegisterer(registry), otelprom.WithoutScopeInfo(), otelprom.WithoutTargetInfo())
	if err != nil {
		return nil, err
	}
	// A series that can't be served is logged and left out, the others are served.
	t := &Telemetry{registry: registry, Metrics: promhttp.HandlerFor(registry, promhttp.HandlerOpts{ErrorHandling: promhttp.ContinueOnError,
		ErrorLog: slog.NewLogLogger(slog.Default().Handler(), slog.LevelError)})}
	meters := []sdkmetric.Option{sdkmetric.WithResource(res), sdkmetric.WithReader(reader)}
	spans := []sdktrace.TracerProviderOption{sdktrace.WithResource(res)}
	if endpoint != "" {
		e, err := connect(ctx, endpoint, proto)
		if err != nil {
			return nil, err
		}
		meters = append(meters, sdkmetric.WithReader(sdkmetric.NewPeriodicReader(e.metrics, sdkmetric.WithInterval(30*time.Second))))
		spans = append(spans, sdktrace.WithBatcher(e.traces))
		logs := sdklog.NewLoggerProvider(sdklog.WithResource(res), sdklog.WithProcessor(sdklog.NewBatchProcessor(e.logs)))
		base := slog.Default().Handler()
		slog.SetDefault(slog.New(fanout{base, &bridge{logger: logs.Logger(service), level: base}}))
		// Only on the standard output: exporting it would fail again.
		otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { slog.New(base).Warn("telemetry not exported", "error", err) }))
		t.shutdown = append(t.shutdown, logs.Shutdown)
	}
	tracer, meter := sdktrace.NewTracerProvider(spans...), sdkmetric.NewMeterProvider(meters...)
	t.shutdown = append(t.shutdown, tracer.Shutdown, meter.Shutdown)
	otel.SetTracerProvider(tracer)
	otel.SetMeterProvider(meter)
	otel.SetTextMapPropagator(propagation.TraceContext{})

	m := meter.Meter(service)
	var errs [3]error
	t.requests, errs[0] = m.Int64Counter("gitness_http_requests", metric.WithDescription("Answered HTTP requests"))
	t.duration, errs[1] = m.Float64Histogram("gitness_http_request_duration", metric.WithUnit("s"), metric.WithDescription("Time to answer the HTTP requests"),
		metric.WithExplicitBucketBoundaries(.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30))
	t.tokens, errs[2] = m.Int64Counter("gitness_ai_tokens", metric.WithDescription("Tokens consumed by the AI assistant"))
	return t, errors.Join(errs[:]...)
}

func connect(ctx context.Context, endpoint, proto string) (e exporters, err error) {
	host, secure := strings.CutPrefix(endpoint, "https://")
	host = strings.TrimRight(strings.TrimPrefix(host, "http://"), "/")
	var errs [3]error
	if proto == "otlp/http" || proto == "http" {
		traces, metrics, logs := []otlptracehttp.Option{otlptracehttp.WithEndpoint(host)}, []otlpmetrichttp.Option{otlpmetrichttp.WithEndpoint(host)}, []otlploghttp.Option{otlploghttp.WithEndpoint(host)}
		if !secure {
			traces, metrics, logs = append(traces, otlptracehttp.WithInsecure()), append(metrics, otlpmetrichttp.WithInsecure()), append(logs, otlploghttp.WithInsecure())
		}
		e.traces, errs[0] = otlptracehttp.New(ctx, traces...)
		e.metrics, errs[1] = otlpmetrichttp.New(ctx, metrics...)
		e.logs, errs[2] = otlploghttp.New(ctx, logs...)
		return e, errors.Join(errs[:]...)
	}
	traces, metrics, logs := []otlptracegrpc.Option{otlptracegrpc.WithEndpoint(host)}, []otlpmetricgrpc.Option{otlpmetricgrpc.WithEndpoint(host)}, []otlploggrpc.Option{otlploggrpc.WithEndpoint(host)}
	if !secure {
		traces, metrics, logs = append(traces, otlptracegrpc.WithInsecure()), append(metrics, otlpmetricgrpc.WithInsecure()), append(logs, otlploggrpc.WithInsecure())
	}
	e.traces, errs[0] = otlptracegrpc.New(ctx, traces...)
	e.metrics, errs[1] = otlpmetricgrpc.New(ctx, metrics...)
	e.logs, errs[2] = otlploggrpc.New(ctx, logs...)
	return e, errors.Join(errs[:]...)
}

// Wrap opens a span per request, in the trace of the caller if it has one.
func (t *Telemetry) Wrap(next http.Handler) http.Handler {
	tracer := otel.Tracer(service)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := tracer.Start(ctx, r.Method, trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(
			attribute.String("http.request.method", r.Method), attribute.String("url.path", strings.ToValidUTF8(r.URL.Path, "\uFFFD"))))
		defer span.End()
		next.ServeHTTP(w, r.WithContext(ctx))
		span.SetAttributes(attribute.String("cid", w.Header().Get("X-Cid")))
	})
}

// methodLabel is the method in the metrics: a client can send any word, and each would be a series.
func methodLabel(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions, http.MethodConnect, http.MethodTrace:
		return method
	}
	return "OTHER"
}

// Observe counts an answered request, and names its span after the route.
func (t *Telemetry) Observe(ctx context.Context, route, method string, status int, took time.Duration) {
	if status == 0 {
		status = 200 // nothing written
	}
	span := trace.SpanFromContext(ctx)
	span.SetName(method + " " + route)
	span.SetAttributes(attribute.String("http.route", route), attribute.Int("http.response.status_code", status))
	if status >= 500 {
		span.SetStatus(codes.Error, http.StatusText(status))
	}
	method = methodLabel(method)
	set := metric.WithAttributes(attribute.String("route", route), attribute.String("method", method), attribute.Int("status", status))
	t.requests.Add(ctx, 1, set)
	t.duration.Record(ctx, took.Seconds(), metric.WithAttributes(attribute.String("route", route), attribute.String("method", method)))
}

// Tokens counts what an answer of the assistant consumed.
func (t *Telemetry) Tokens(ctx context.Context, provider string, input, output, cached int64) {
	for kind, n := range map[string]int64{"input": input, "output": output, "cached": cached} {
		t.tokens.Add(ctx, n, metric.WithAttributes(attribute.String("provider", provider), attribute.String("kind", kind)))
	}
}

// Stop sends what is left.
func (t *Telemetry) Stop() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, f := range t.shutdown {
		_ = f(ctx)
	}
}
