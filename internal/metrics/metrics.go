// Package metrics exposes Prometheus counters for triggers, failures,
// lock conflicts, and the live registry.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// Metrics is a private registry so tests can construct more than one.
type Metrics struct {
	Registry          *prometheus.Registry
	TriggerTotal      *prometheus.CounterVec
	TriggerFailures   prometheus.Counter
	LockConflicts     prometheus.Counter
	RegistryInstances prometheus.Gauge
	EnabledJobs       prometheus.Gauge
	CallbackTotal     *prometheus.CounterVec
	TriggerDuration   prometheus.Histogram
	TickDuration      prometheus.Histogram
}

// New registers the RoundJob collectors on a fresh private Prometheus registry.
func New() *Metrics {
	return NewWithRegistry(nil)
}

// NewWithRegistry registers RoundJob collectors onto reg (or creates a new registry when nil).
func NewWithRegistry(reg *prometheus.Registry) *Metrics {
	ownsReg := false
	if reg == nil {
		reg = prometheus.NewRegistry()
		ownsReg = true
	}
	m := &Metrics{
		Registry: reg,
		TriggerTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "roundjob_trigger_total",
			Help: "Trigger attempts by result (success, failure, no_executor, lock_conflict, duplicate).",
		}, []string{"result"}),
		TriggerFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "roundjob_trigger_failures_total",
			Help: "Triggers that failed to call an executor or were rejected by one.",
		}),
		LockConflicts: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "roundjob_lock_conflicts_total",
			Help: "Fire slots skipped because lock:trigger:{jobId}:{fireTimeMs} was already held.",
		}),
		RegistryInstances: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "roundjob_registry_instances",
			Help: "Live executor registry keys (registry:inst:*).",
		}),
		EnabledJobs: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "roundjob_jobs_enabled",
			Help: "Enabled jobs observed on the latest scheduler tick.",
		}),
		CallbackTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "roundjob_callback_total",
			Help: "Executor callbacks by handle code class.",
		}, []string{"result"}),
		TriggerDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "roundjob_trigger_duration_seconds",
			Help:    "Time spent routing and calling the executor for one fire.",
			Buckets: prometheus.DefBuckets,
		}),
		TickDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "roundjob_scheduler_tick_duration_seconds",
			Help:    "Wall time of one scheduler tick across all due jobs.",
			Buckets: prometheus.DefBuckets,
		}),
	}
	collectors := []prometheus.Collector{
		m.TriggerTotal,
		m.TriggerFailures,
		m.LockConflicts,
		m.RegistryInstances,
		m.EnabledJobs,
		m.CallbackTotal,
		m.TriggerDuration,
		m.TickDuration,
	}
	if ownsReg {
		collectors = append(collectors,
			prometheus.NewGoCollector(),
			prometheus.NewProcessCollector(prometheus.ProcessCollectorOpts{}),
		)
	}
	for _, c := range collectors {
		if err := reg.Register(c); err != nil {
			if are, ok := err.(prometheus.AlreadyRegisteredError); ok {
				_ = are
				continue
			}
			panic(err)
		}
	}
	return m
}

// ObserveTrigger records one fire outcome.
func (m *Metrics) ObserveTrigger(result string) {
	if m == nil {
		return
	}
	m.TriggerTotal.WithLabelValues(result).Inc()
	switch result {
	case "failure", "no_executor":
		m.TriggerFailures.Inc()
	case "lock_conflict":
		m.LockConflicts.Inc()
	}
}

// ObserveCallback records an executor callback.
func (m *Metrics) ObserveCallback(handleCode int) {
	if m == nil {
		return
	}
	result := "other"
	switch {
	case handleCode == 200:
		result = "success"
	case handleCode >= 500:
		result = "failure"
	}
	m.CallbackTotal.WithLabelValues(result).Inc()
}

// CounterValue reads a counter. It is used by the console stats endpoint.
func CounterValue(c prometheus.Counter) float64 {
	if c == nil {
		return 0
	}
	var metric dto.Metric
	if err := c.Write(&metric); err != nil || metric.Counter == nil {
		return 0
	}
	return metric.Counter.GetValue()
}
