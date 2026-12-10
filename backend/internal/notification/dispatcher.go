package notification

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	db "github.com/VitaliAndrushkevich/pulse/internal/store/postgres"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// LogLevel controls verbosity of notification delivery logs.
type LogLevel int

const (
	// LogLevelWarn logs only errors and warnings (default).
	LogLevelWarn LogLevel = iota
	// LogLevelInfo logs delivery events with payload details.
	LogLevelInfo
)

// ParseLogLevel parses PULSE_LOG_LEVEL from environment.
// Returns LogLevelWarn by default.
func ParseLogLevel() LogLevel {
	switch strings.ToLower(os.Getenv("PULSE_LOG_LEVEL")) {
	case "info", "debug":
		return LogLevelInfo
	default:
		return LogLevelWarn
	}
}

// EmailDeliverer is the interface the Dispatcher uses to send email notifications.
type EmailDeliverer interface {
	SendNotification(ctx context.Context, recipients []string, data TemplateData) error
}

// WebhookDeliverer is the interface the Dispatcher uses to send webhook notifications.
type WebhookDeliverer interface {
	Deliver(ctx context.Context, config interface{}, data TemplateData) error
}

// webhookDeliverAdapter adapts webhook.Client to the WebhookDeliverer interface.
type webhookDeliverAdapter struct {
	deliverFn func(ctx context.Context, rawConfig json.RawMessage, secretKey []byte, data TemplateData) error
	secretKey []byte
}

func (a *webhookDeliverAdapter) Deliver(ctx context.Context, config interface{}, data TemplateData) error {
	raw, ok := config.(json.RawMessage)
	if !ok {
		return NewNonRetryableError(fmt.Errorf("webhook: invalid config type"))
	}
	return a.deliverFn(ctx, raw, a.secretKey, data)
}

// Dispatcher is the main notification orchestrator. It manages a buffered
// channel of delivery jobs and a pool of worker goroutines that process them.
type Dispatcher struct {
	cfg       DispatcherConfig
	queries   *db.Queries
	pool      *pgxpool.Pool
	jobs      chan DeliveryJob
	metrics   *Metrics
	state     *StateTracker
	done      chan struct{}
	wg        sync.WaitGroup
	stopOnce  sync.Once
	runCtx    context.Context
	cancelRun context.CancelFunc
	retries   *RetryQueue

	// stopping is set to 1 when shutdown is initiated.
	// Used by Enqueue to reject new jobs during shutdown.
	stopping atomic.Int32

	// dispatchFn is an optional override for the dispatch method.
	// Used for testing; when nil, the default dispatch logic is used.
	dispatchFn func(DeliveryJob) error

	// Delivery clients — set via SetSMTPClient / SetWebhookClient after construction.
	smtpClient   EmailDeliverer
	smtpMu       sync.RWMutex
	webhookDelFn func(ctx context.Context, rawConfig json.RawMessage, secretKey []byte, data TemplateData) error
	nativeDelFn  func(context.Context, string, json.RawMessage, []byte, TemplateData, uuid.UUID) error
	secretKey    []byte
	logLevel     LogLevel
}

// NewDispatcher creates a new Dispatcher with the given configuration.
// The jobs channel is created with capacity from cfg.BufferSize (default 256).
func NewDispatcher(cfg DispatcherConfig, queries *db.Queries, pool *pgxpool.Pool, metrics *Metrics, state *StateTracker, secretKey []byte) *Dispatcher {
	if cfg.BufferSize <= 0 {
		cfg.BufferSize = 256
	}
	if cfg.Workers <= 0 {
		cfg.Workers = 10
	}
	if cfg.DrainTimeout <= 0 {
		cfg.DrainTimeout = 30 * time.Second
	}

	runCtx, cancelRun := context.WithCancel(context.Background())
	d := &Dispatcher{
		cfg:       cfg,
		queries:   queries,
		pool:      pool,
		jobs:      make(chan DeliveryJob, cfg.BufferSize),
		metrics:   metrics,
		state:     state,
		done:      make(chan struct{}),
		secretKey: secretKey,
		logLevel:  ParseLogLevel(),
		runCtx:    runCtx,
		cancelRun: cancelRun,
	}
	d.retries = NewRetryQueue(d.jobs, metrics.RetryQueueSize)
	d.retries.onDrop = func(job DeliveryJob) { metrics.DroppedTotal.WithLabelValues(classifyChannelType(job)).Inc() }
	return d
}

// SetSMTPClient sets the SMTP delivery client. Thread-safe — can be updated
// at runtime when SMTP settings change.
func (d *Dispatcher) SetSMTPClient(client EmailDeliverer) {
	d.smtpMu.Lock()
	defer d.smtpMu.Unlock()
	d.smtpClient = client
}

// getSMTPClient returns the current SMTP client (thread-safe).
func (d *Dispatcher) getSMTPClient() EmailDeliverer {
	d.smtpMu.RLock()
	defer d.smtpMu.RUnlock()
	return d.smtpClient
}

// SetWebhookDeliverFn sets the webhook delivery function used by dispatch().
func (d *Dispatcher) SetWebhookDeliverFn(fn func(ctx context.Context, rawConfig json.RawMessage, secretKey []byte, data TemplateData) error) {
	d.webhookDelFn = fn
}

// SetNativeDeliverFn wires native providers without a dependency cycle.
func (d *Dispatcher) SetNativeDeliverFn(fn func(context.Context, string, json.RawMessage, []byte, TemplateData, uuid.UUID) error) {
	d.nativeDelFn = fn
}

// Start launches the worker goroutines. Each worker reads from the jobs channel,
// dispatches the delivery, and logs the result.
func (d *Dispatcher) Start() {
	for i := range d.cfg.Workers {
		d.wg.Add(1)
		go d.worker(i)
	}
	log.Printf("notification: dispatcher started with %d workers, buffer size %d", d.cfg.Workers, d.cfg.BufferSize)
}

// Stop signals all workers to stop and waits for them to finish.
// Deprecated: Use Shutdown for graceful drain with timeout.
func (d *Dispatcher) Stop() {
	d.stopOnce.Do(func() {
		d.stopping.Store(1)
		d.retries.Stop()
		close(d.done)
		d.cancelRun()
	})
	d.wg.Wait()
	log.Printf("notification: dispatcher stopped")
}

// Shutdown performs a graceful shutdown of the dispatcher:
//  1. Stops accepting new jobs (Enqueue will drop them).
//  2. Closes the done channel to signal workers to finish their current job and exit.
//  3. Drains remaining jobs from the buffered channel by processing them.
//  4. Waits for all in-flight deliveries to complete within DrainTimeout.
//  5. If the timeout expires, logs the count of abandoned notifications and returns.
func (d *Dispatcher) Shutdown(ctx context.Context) {
	d.stopOnce.Do(func() {
		d.stopping.Store(1)
		d.retries.Stop()
		close(d.done)
	})
	drainCtx, cancel := context.WithTimeout(ctx, d.cfg.DrainTimeout)
	defer cancel()
	stopCancel := context.AfterFunc(drainCtx, d.cancelRun)
	defer stopCancel()
	waitDone := make(chan struct{})
	go func() { d.wg.Wait(); close(waitDone) }()
	select {
	case <-waitDone:
		d.cancelRun()
		log.Printf("notification: shutdown complete")
	case <-drainCtx.Done():
		d.cancelRun()
		log.Printf("notification: shutdown timeout, %d jobs abandoned", len(d.jobs))
	}
}

// Enqueue attempts to place a DeliveryJob onto the buffered channel.
// If the buffer is full or shutdown is in progress, the notification is dropped
// (non-blocking) and the DroppedTotal counter is incremented.
func (d *Dispatcher) Enqueue(job DeliveryJob) {
	// Reject new jobs during shutdown.
	if d.stopping.Load() != 0 {
		channelType := classifyChannelType(job)
		d.metrics.DroppedTotal.WithLabelValues(channelType).Inc()
		log.Printf("notification: job dropped (shutting down) monitor=%s trigger=%s", job.MonitorID, job.TriggerType)
		return
	}

	select {
	case d.jobs <- job:
		// Successfully enqueued.
	default:
		// Buffer full — drop with metrics and warning log.
		channelType := classifyChannelType(job)
		d.metrics.DroppedTotal.WithLabelValues(channelType).Inc()
		log.Printf("notification: job dropped (buffer full) monitor=%s trigger=%s", job.MonitorID, job.TriggerType)
	}
}

// worker is the main loop for a single worker goroutine. It dequeues jobs,
// dispatches them, and updates metrics.
func (d *Dispatcher) worker(id int) {
	defer d.wg.Done()

	for {
		select {
		case job, ok := <-d.jobs:
			if !ok {
				return
			}
			d.processJob(d.runCtx, id, job)

		case <-d.done:
			// Drain with the existing bounded workers, never one goroutine per job.
			for {
				select {
				case <-d.runCtx.Done():
					return
				case job := <-d.jobs:
					d.processJob(d.runCtx, id, job)
				default:
					return
				}
			}
		}
	}
}

// processJob handles a single delivery job with panic recovery and metric tracking.
func (d *Dispatcher) processJob(ctx context.Context, workerID int, job DeliveryJob) {
	if delay := d.retries.Cooldown(job.ChannelID); delay > 0 {
		if d.stopping.Load() == 0 {
			d.retries.Defer(job, delay)
		}
		return
	}
	channelType := classifyChannelType(job)

	// Increment in-flight gauge.
	d.metrics.InFlight.Inc()
	defer d.metrics.InFlight.Dec()

	// Panic recovery — worker must never crash. Records failure in delivery_logs.
	defer func() {
		if r := recover(); r != nil {
			log.Printf("notification: worker %d panic recovered: %v (monitor=%s trigger=%s)",
				workerID, r, job.MonitorID, job.TriggerType)
			d.metrics.DeliveriesTotal.WithLabelValues(channelType, "failure").Inc()

			// Record panic as a delivery failure in the logs.
			panicDetail := fmt.Sprintf("panic: %v", r)
			d.LogDelivery(ctx, job.ChannelID, job.MonitorID, job.BindingID,
				job.TriggerType, job.Attempt, "failure", panicDetail)
		}
	}()

	// Dispatch the job to the appropriate delivery channel.
	err := d.dispatchContext(ctx, &job)
	channelType = classifyChannelType(job)

	if err != nil {
		d.metrics.DeliveriesTotal.WithLabelValues(channelType, "failure").Inc()
		log.Printf("notification: delivery failed worker=%d monitor=%s channel=%s trigger=%s attempt=%d/%d err=%v",
			workerID, job.MonitorID, job.ChannelID, job.TriggerType, job.Attempt, job.MaxAttempts, err)

		// Record failure in delivery_logs.
		d.LogDelivery(ctx, job.ChannelID, job.MonitorID, job.BindingID,
			job.TriggerType, job.Attempt, "failure", err.Error())
		if d.stopping.Load() == 0 {
			d.retries.Schedule(job, err)
		}
	} else {
		d.metrics.DeliveriesTotal.WithLabelValues(channelType, "success").Inc()
		log.Printf("notification: delivery success worker=%d monitor=%s channel=%s trigger=%s attempt=%d",
			workerID, job.MonitorID, job.ChannelID, job.TriggerType, job.Attempt)

		// Record success in delivery_logs.
		d.LogDelivery(ctx, job.ChannelID, job.MonitorID, job.BindingID,
			job.TriggerType, job.Attempt, "success", "")
	}
}

// dispatch routes the job to the appropriate delivery method based on channel type.
func (d *Dispatcher) dispatch(job DeliveryJob) error {
	return d.dispatchContext(d.runCtx, &job)
}

func (d *Dispatcher) dispatchContext(parent context.Context, job *DeliveryJob) error {
	// Allow test injection of dispatch behavior.
	if d.dispatchFn != nil {
		return d.dispatchFn(*job)
	}

	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()

	// Load the channel from DB to determine type and config.
	channel, err := d.queries.GetChannel(ctx, job.ChannelID)
	if err != nil {
		return NewNonRetryableError(fmt.Errorf("dispatch: failed to load channel %s: %w", job.ChannelID, err))
	}

	job.ChannelType = channel.ChannelType
	job.Payload.TriggerType = job.TriggerType
	// Enrich payload with monitor details if not already populated.
	if job.Payload.Monitor.Name == "" {
		d.enrichPayload(ctx, job)
	}

	switch {
	case channel.ChannelType == "email":
		return d.deliverEmail(ctx, channel, *job)
	case channel.ChannelType == "webhook":
		return d.deliverWebhook(ctx, channel, *job)
	case isNativeChannelType(channel.ChannelType):
		if d.nativeDelFn == nil {
			return NewNonRetryableError(fmt.Errorf("dispatch: native provider not configured"))
		}
		return d.nativeDelFn(ctx, channel.ChannelType, channel.Config, d.secretKey, job.Payload, job.ID)
	default:
		return NewNonRetryableError(fmt.Errorf("dispatch: unsupported channel type %q", channel.ChannelType))
	}
}

// deliverEmail sends an email notification using the configured SMTP client.
func (d *Dispatcher) deliverEmail(ctx context.Context, channel db.NotificationChannel, job DeliveryJob) error {
	client := d.getSMTPClient()
	if client == nil {
		return NewNonRetryableError(fmt.Errorf("dispatch: SMTP not configured"))
	}

	// Parse email config to get recipients.
	type emailCfg struct {
		Recipients []string `json:"recipients"`
	}
	var cfg emailCfg
	if err := json.Unmarshal(channel.Config, &cfg); err != nil {
		return NewNonRetryableError(fmt.Errorf("dispatch: invalid email config: %w", err))
	}
	if len(cfg.Recipients) == 0 {
		return NewNonRetryableError(fmt.Errorf("dispatch: no email recipients configured"))
	}

	if d.logLevel >= LogLevelInfo {
		log.Printf("notification: delivering email monitor=%s trigger=%s recipients=%v payload=%+v",
			job.MonitorID, job.TriggerType, cfg.Recipients, job.Payload)
	}

	return client.SendNotification(ctx, cfg.Recipients, job.Payload)
}

// deliverWebhook sends a webhook notification.
func (d *Dispatcher) deliverWebhook(ctx context.Context, channel db.NotificationChannel, job DeliveryJob) error {
	if d.webhookDelFn == nil {
		return NewNonRetryableError(fmt.Errorf("dispatch: webhook client not configured"))
	}

	if d.logLevel >= LogLevelInfo {
		log.Printf("notification: delivering webhook monitor=%s trigger=%s channel=%s payload=%+v",
			job.MonitorID, job.TriggerType, job.ChannelID, job.Payload)
	}

	return d.webhookDelFn(ctx, channel.Config, d.secretKey, job.Payload)
}

// enrichPayload fills in monitor name/URL/target and incident data from the database.
func (d *Dispatcher) enrichPayload(ctx context.Context, job *DeliveryJob) {
	// Set BaseURL for "View Monitor" link generation.
	job.Payload.BaseURL = d.cfg.BaseURL

	row, err := d.queries.GetMonitor(ctx, job.MonitorID)
	if err != nil {
		log.Printf("notification: enrich payload failed monitor=%s: %v", job.MonitorID, err)
		return
	}
	job.Payload.Monitor.Name = row.Name
	job.Payload.Monitor.Target = row.Target
	// URL is typically same as target for HTTP monitors.
	if row.Type == "http" || row.Type == "http3" || row.Type == "https" {
		job.Payload.Monitor.URL = row.Target
	}

	// The incident this event belongs to: it may already be resolved (recovery is
	// recorded before the notification is delivered), so look at the event time.
	at := job.Payload.Timestamp
	if at.IsZero() {
		at = time.Now()
	}
	if incident, err := d.queries.GetIncidentAt(ctx, db.GetIncidentAtParams{MonitorID: job.MonitorID, StartedAt: at}); err == nil {
		job.Payload.Incident = incidentData(incident, at)
	}
	// No incident found (pgx.ErrNoRows): leave Incident zero so templates hide it.
}

// incidentData measures the incident up to its resolution, or up to the event time
// while it is still open. Delivery delay and retries therefore never change it.
func incidentData(incident db.Incident, at time.Time) IncidentData {
	end := at
	if incident.ResolvedAt.Valid {
		end = incident.ResolvedAt.Time
	}
	return IncidentData{
		ID:        incident.ID,
		StartedAt: incident.StartedAt,
		Duration:  max(end.Sub(incident.StartedAt), 0),
		Cause:     cleanCause(incident.Cause),
	}
}

// cleanCause makes a checker error safe for one-line notification text.
func cleanCause(cause *string) string {
	if cause == nil {
		return ""
	}
	s := strings.Join(strings.Fields(*cause), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:199]) + "…"
	}
	return s
}

// isNativeChannelType reports whether a channel type is delivered by the native provider.
func isNativeChannelType(kind string) bool {
	switch kind {
	case "slack", "matrix", "telegram", "sns":
		return true
	}
	return false
}

// classifyChannelType uses a bounded set of metric labels.
func classifyChannelType(job DeliveryJob) string {
	switch job.ChannelType {
	case "email", "webhook", "slack", "matrix", "telegram", "sns":
		return job.ChannelType
	default:
		return "unknown"
	}
}
