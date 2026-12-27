package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/notify"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

const (
	defaultNotifyInterval          = 5 * time.Minute
	minNotifyInterval              = 1 * time.Minute
	maxNotifyInterval              = 60 * time.Minute
	maxConcurrentChannelDispatches = 4
	maxConcurrentRuleEvaluations   = 4
	notificationSenderPanicError   = "notification sender panicked"
)

type notificationLoopEntry struct {
	wg      sync.WaitGroup
	ctx     context.Context
	done    chan struct{}
	version uint64
}

var notificationLoops struct {
	mu      sync.Mutex
	active  map[core.App]*notificationLoopEntry
	version uint64
}

func notificationInterval() time.Duration {
	raw := strings.TrimSpace(os.Getenv("TOKENPULSE_NOTIFY_INTERVAL"))
	if raw == "" {
		return defaultNotifyInterval
	}
	var d time.Duration
	if parsed, err := time.ParseDuration(raw); err == nil {
		d = parsed
	} else if mins, err := strconv.Atoi(raw); err == nil && mins > 0 {
		d = time.Duration(mins) * time.Minute
	} else {
		return defaultNotifyInterval
	}
	if d < minNotifyInterval {
		return minNotifyInterval
	}
	if d > maxNotifyInterval {
		return maxNotifyInterval
	}
	return d
}

// StartNotificationLoop launches the background budget evaluation and scheduled report loop.
// It returns a wait function that blocks until the background goroutine has exited.
func StartNotificationLoop(ctx context.Context, app core.App, pricingSvc *pricing.Service) func() {
	if app == nil {
		return func() {}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var loop *notificationLoopEntry
	for {
		notificationLoops.mu.Lock()
		if notificationLoops.active == nil {
			notificationLoops.active = make(map[core.App]*notificationLoopEntry)
		}
		if existing := notificationLoops.active[app]; existing != nil {
			if existing.ctx.Err() == nil {
				notificationLoops.mu.Unlock()
				return existing.wg.Wait
			}
			done := existing.done
			notificationLoops.mu.Unlock()
			<-done
			continue
		}
		notificationLoops.version++
		loop = &notificationLoopEntry{
			ctx:     ctx,
			done:    make(chan struct{}),
			version: notificationLoops.version,
		}
		loop.wg.Add(1)
		notificationLoops.active[app] = loop
		notificationLoops.mu.Unlock()
		break
	}

	n := newNotifier(app, pricingSvc)
	interval := notificationInterval()

	go func() {
		defer func() {
			notificationLoops.mu.Lock()
			if current := notificationLoops.active[app]; current == loop && current.version == loop.version {
				delete(notificationLoops.active, app)
			}
			close(loop.done)
			notificationLoops.mu.Unlock()
			loop.wg.Done()
		}()

		initTimer := time.NewTimer(1 * time.Minute)
		defer initTimer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-initTimer.C:
			n.runOnceSafely(ctx)
		}

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				n.runOnceSafely(ctx)
			}
		}
	}()
	return loop.wg.Wait
}

type channelTickState struct {
	mu       sync.Mutex
	probing  bool
	probeCh  chan struct{}
	verified bool
	degraded bool
	errMsg   string
}

var channelDeliveryVersions struct {
	mu    sync.Mutex
	byApp map[core.App]map[string]uint64
}

type notifier struct {
	app         core.App
	pricing     *pricing.Service
	sender      *notify.Sender
	now         func() time.Time
	mu          sync.Mutex
	runChannels map[string]*core.Record

	tickMu        sync.Mutex
	channelStates map[string]*channelTickState
}

func newNotifier(app core.App, pricingSvc *pricing.Service) *notifier {
	return newNotifierWithSender(app, pricingSvc, notify.NewSender(notify.AllowPrivateFromEnv()))
}

func newNotifierWithSender(app core.App, pricingSvc *pricing.Service, sender *notify.Sender) *notifier {
	return &notifier{
		app:     app,
		pricing: pricingSvc,
		sender:  sender,
		now:     func() time.Time { return time.Now().UTC() },
	}
}

func updateChannelDeliveryStatus(app core.App, id string, ok bool, lastErr string, sentAt time.Time) error {
	version := nextChannelDeliveryVersion(app, id)
	return updateChannelDeliveryStatusVersioned(app, id, version, ok, lastErr, sentAt)
}

func nextChannelDeliveryVersion(app core.App, id string) uint64 {
	channelDeliveryVersions.mu.Lock()
	defer channelDeliveryVersions.mu.Unlock()
	if channelDeliveryVersions.byApp == nil {
		channelDeliveryVersions.byApp = make(map[core.App]map[string]uint64)
	}
	versions := channelDeliveryVersions.byApp[app]
	if versions == nil {
		versions = make(map[string]uint64)
		channelDeliveryVersions.byApp[app] = versions
	}
	versions[id]++
	return versions[id]
}

func updateChannelDeliveryStatusVersioned(app core.App, id string, version uint64, ok bool, lastErr string, sentAt time.Time) error {
	channelDeliveryVersions.mu.Lock()
	defer channelDeliveryVersions.mu.Unlock()
	if versions := channelDeliveryVersions.byApp[app]; versions == nil || versions[id] != version {
		return nil
	}
	if ok {
		_, err := app.DB().NewQuery(`
			UPDATE notification_channels
			SET last_status = 'ok',
				last_error = '',
				last_sent_at = {:last_sent_at}
			WHERE id = {:id}
		`).Bind(dbx.Params{
			"id":           id,
			"last_sent_at": sentAt.UTC().Format(sqliteTimeLayout),
		}).Execute()
		return err
	}
	_, err := app.DB().NewQuery(`
		UPDATE notification_channels
		SET last_status = 'error',
			last_error = {:last_error}
		WHERE id = {:id}
	`).Bind(dbx.Params{
		"id":         id,
		"last_error": lastErr,
	}).Execute()
	return err
}

func (n *notifier) runOnce(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	n.mu.Lock()
	defer n.mu.Unlock()

	if ctx.Err() != nil {
		return
	}

	// Preload enabled channels and initialize per-tick channel health tracking.
	if channels, err := n.app.FindRecordsByFilter("notification_channels", "enabled = true", "", 0, 0); err == nil {
		n.runChannels = make(map[string]*core.Record, len(channels))
		for _, ch := range channels {
			n.runChannels[ch.Id] = ch
		}
		defer func() {
			n.runChannels = nil
		}()
	}
	n.tickMu.Lock()
	n.channelStates = make(map[string]*channelTickState)
	n.tickMu.Unlock()
	defer func() {
		n.tickMu.Lock()
		n.channelStates = nil
		n.tickMu.Unlock()
	}()

	budgets, err := n.app.FindRecordsByFilter("budgets", "enabled = true", "", 0, 0)
	if err != nil {
		n.app.Logger().Warn("load enabled budgets failed", "error", err)
	} else {
		n.runRuleBatch(ctx, budgets, func(rec *core.Record) {
			if err := n.evaluateBudget(ctx, rec); err != nil {
				n.app.Logger().Warn("evaluate budget failed", "budget_id", rec.Id, "error", err)
			}
		})
	}

	reports, err := n.app.FindRecordsByFilter("report_schedules", "enabled = true", "", 0, 0)
	if err != nil {
		n.app.Logger().Warn("load enabled report schedules failed", "error", err)
	} else {
		n.runRuleBatch(ctx, reports, func(rec *core.Record) {
			if err := n.evaluateReport(ctx, rec); err != nil {
				n.app.Logger().Warn("evaluate report schedule failed", "report_id", rec.Id, "error", err)
			}
		})
	}

	alerts, err := n.app.FindRecordsByFilter("device_alerts", "enabled = true", "", 0, 0)
	if err != nil {
		n.app.Logger().Warn("load enabled device alerts failed", "error", err)
	} else {
		n.runRuleBatch(ctx, alerts, func(rec *core.Record) {
			if err := n.evaluateDeviceAlert(ctx, rec); err != nil {
				n.app.Logger().Warn("evaluate device alert failed", "alert_id", rec.Id, "error", err)
			}
		})
	}
}

func (n *notifier) runOnceSafely(ctx context.Context) {
	defer func() {
		if recovered := recover(); recovered != nil && n.app != nil {
			n.app.Logger().Warn("notification tick panicked", "panic", fmt.Sprint(recovered))
		}
	}()
	n.runOnce(ctx)
}

func (n *notifier) runRuleBatch(ctx context.Context, records []*core.Record, eval func(*core.Record)) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(records) == 0 || ctx.Err() != nil {
		return
	}
	safeEval := func(rec *core.Record) {
		defer func() {
			if recovered := recover(); recovered != nil && n.app != nil {
				n.app.Logger().Warn("notification rule panicked", "panic", fmt.Sprint(recovered))
			}
		}()
		eval(rec)
	}
	if len(records) == 1 {
		safeEval(records[0])
		return
	}
	workers := maxConcurrentRuleEvaluations
	if len(records) < workers {
		workers = len(records)
	}
	jobs := make(chan *core.Record)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for rec := range jobs {
				if ctx.Err() != nil {
					return
				}
				safeEval(rec)
			}
		}()
	}
	for _, rec := range records {
		if ctx.Err() != nil {
			break
		}
		select {
		case jobs <- rec:
		case <-ctx.Done():
			close(jobs)
			wg.Wait()
			return
		}
	}
	close(jobs)
	wg.Wait()
}

func (n *notifier) getChannelTickState(id string) *channelTickState {
	n.tickMu.Lock()
	defer n.tickMu.Unlock()
	if n.channelStates == nil {
		return nil
	}
	st, ok := n.channelStates[id]
	if !ok {
		st = &channelTickState{}
		n.channelStates[id] = st
	}
	return st
}

// acquireChannelSend checks per-tick degradation for channel id.
// If the channel is already degraded in this tick, degraded=true and cachedErr is returned immediately.
// If this is the first send to an unverified channel in this tick, isProber=true and the caller must
// call finish(sendErr, errMsg) when done so concurrent rules sharing the same dead channel short-circuit.
func (n *notifier) acquireChannelSend(ctx context.Context, id string) (degraded bool, cachedErr string, finish func(sendErr error, errMsg string), ctxErr error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, "", nil, err
	}
	st := n.getChannelTickState(id)
	if st == nil {
		return false, "", nil, nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return false, "", nil, err
		}
		st.mu.Lock()
		if st.degraded {
			msg := st.errMsg
			st.mu.Unlock()
			return true, msg, nil, nil
		}
		if st.verified {
			st.mu.Unlock()
			return false, "", func(sendErr error, errMsg string) {
				if sendErr != nil && isDegradingChannelError(sendErr) {
					st.mu.Lock()
					st.degraded = true
					st.errMsg = errMsg
					st.mu.Unlock()
				}
			}, nil
		}
		if st.probing {
			ch := st.probeCh
			st.mu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return false, "", nil, ctx.Err()
			}
		}
		st.probing = true
		probeCh := make(chan struct{})
		st.probeCh = probeCh
		st.mu.Unlock()

		var doneOnce sync.Once
		finishFn := func(sendErr error, errMsg string) {
			doneOnce.Do(func() {
				st.mu.Lock()
				degrading, verified := channelSendOutcome(sendErr)
				if degrading {
					st.degraded = true
					st.errMsg = errMsg
				} else if verified {
					st.verified = true
				}
				st.probing = false
				st.probeCh = nil
				close(probeCh)
				st.mu.Unlock()
			})
		}
		if ctx.Done() != nil {
			go func() {
				select {
				case <-ctx.Done():
					finishFn(ctx.Err(), "")
				case <-probeCh:
				}
			}()
		}
		return false, "", finishFn, nil
	}
}

func channelSendOutcome(err error) (degraded, verified bool) {
	defer func() {
		if recover() != nil {
			degraded = false
			verified = false
		}
	}()
	if err != nil && isDegradingChannelError(err) {
		return true, false
	}
	return false, err == nil || !errors.Is(err, context.Canceled)
}

func isDegradingChannelError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if notify.IsTransportError(err) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	msg := err.Error()
	return msg == "request timed out" ||
		msg == "connection failed" ||
		msg == "target host lookup failed" ||
		msg == "tls handshake failed" ||
		msg == notify.ErrBlockedDestination.Error() ||
		msg == notificationSenderPanicError
}

func (n *notifier) scopeOwners(ownerID, scope, teamGroup string) ([]string, bool, error) {
	ownerRec, err := n.app.FindRecordById("users", ownerID)
	if err != nil || ownerRec == nil {
		return nil, false, fmt.Errorf("owner account not found")
	}
	isAdmin := strings.EqualFold(ownerRec.GetString("role"), "admin")

	switch scope {
	case protocol.NotifyScopePersonal:
		return []string{ownerRec.Id}, false, nil
	case protocol.NotifyScopeGlobal:
		if !isAdmin {
			return nil, false, fmt.Errorf("global scope requires admin role")
		}
		return nil, true, nil
	case protocol.NotifyScopeTeam:
		tg := strings.TrimSpace(teamGroup)
		if tg == "" {
			return nil, false, fmt.Errorf("team_group is required")
		}
		if !isAdmin {
			ownerGroup := strings.TrimSpace(ownerRec.GetString("team_group"))
			if !ownerRec.GetBool("share_team_view") || ownerGroup == "" || ownerGroup != tg {
				return nil, false, fmt.Errorf("team scope requires active team view sharing")
			}
		}
		peers, err := n.app.FindRecordsByFilter(
			"users",
			"team_group = {:team_group} && share_team_view = true",
			"",
			0,
			0,
			map[string]any{"team_group": tg},
		)
		if err != nil {
			return nil, false, fmt.Errorf("load team members: %w", err)
		}
		ids := make([]string, 0, len(peers))
		for _, p := range peers {
			ids = append(ids, p.Id)
		}
		return ids, false, nil
	default:
		return nil, false, fmt.Errorf("invalid scope %q", scope)
	}
}

func (n *notifier) dispatchToChannels(ctx context.Context, ownerID string, channelIDs []string, msg notify.Message) (attempted, succeeded int, firstErr string) {
	now := n.now().UTC()
	seen := make(map[string]struct{}, len(channelIDs))
	type dispatchTarget struct {
		id string
		ch notify.Channel
	}
	targets := make([]dispatchTarget, 0, len(channelIDs))
	for _, id := range channelIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		var chRec *core.Record
		var err error
		if n.runChannels != nil {
			chRec = n.runChannels[id]
		} else {
			chRec, err = n.app.FindRecordById("notification_channels", id)
		}
		if err != nil || chRec == nil || chRec.GetString("owner") != ownerID || !chRec.GetBool("enabled") {
			continue
		}
		targets = append(targets, dispatchTarget{
			id: chRec.Id,
			ch: channelRecordToNotify(chRec),
		})
	}
	if len(targets) == 0 {
		return 0, 0, ""
	}

	type dispatchResult struct {
		id      string
		version uint64
		ok      bool
		skipped bool
		errMsg  string
	}
	results := make([]dispatchResult, len(targets))

	deliver := func(idx int, t dispatchTarget) {
		degraded, cachedErr, finish, ctxErr := n.acquireChannelSend(ctx, t.id)
		if ctxErr != nil {
			results[idx] = dispatchResult{
				id:      t.id,
				skipped: true,
				errMsg:  notify.SanitizeError(ctxErr, t.ch.Secret, t.ch.URL),
			}
			return
		}
		if degraded {
			results[idx] = dispatchResult{
				id:      t.id,
				skipped: true,
				errMsg:  cachedErr,
			}
			return
		}
		version := nextChannelDeliveryVersion(n.app, t.id)
		var sendErr error
		var errMsg string
		defer func() {
			if recovered := recover(); recovered != nil {
				sendErr = errors.New(notificationSenderPanicError)
				errMsg = notificationSenderPanicError
				results[idx] = dispatchResult{id: t.id, version: version, errMsg: errMsg}
			}
			if finish != nil {
				finish(sendErr, errMsg)
			}
		}()
		sendErr = n.sender.Send(ctx, t.ch, msg)
		if sendErr != nil {
			errMsg = notify.SanitizeError(sendErr, t.ch.Secret, t.ch.URL)
			results[idx] = dispatchResult{
				id:      t.id,
				version: version,
				errMsg:  errMsg,
			}
			return
		}
		results[idx] = dispatchResult{
			id:      t.id,
			version: version,
			ok:      true,
		}
	}

	if len(targets) == 1 {
		deliver(0, targets[0])
	} else {
		sem := make(chan struct{}, maxConcurrentChannelDispatches)
		var wg sync.WaitGroup
		for idx, t := range targets {
			wg.Add(1)
			go func(idx int, t dispatchTarget) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				deliver(idx, t)
			}(idx, t)
		}
		wg.Wait()
	}

	attempted = len(targets)
	for _, res := range results {
		if res.ok {
			succeeded++
			_ = updateChannelDeliveryStatusVersioned(n.app, res.id, res.version, true, "", now)
			continue
		}
		if firstErr == "" {
			firstErr = res.errMsg
		}
		if !res.skipped {
			_ = updateChannelDeliveryStatusVersioned(n.app, res.id, res.version, false, res.errMsg, now)
		}
	}
	return attempted, succeeded, firstErr
}

func (n *notifier) dashboardLink() string {
	if n.app == nil || n.app.Settings() == nil {
		return ""
	}
	return notify.SanitizeDashboardLink(n.app.Settings().Meta.AppURL)
}

func channelRecordToNotify(rec *core.Record) notify.Channel {
	return notify.Channel{
		Type:   rec.GetString("type"),
		URL:    rec.GetString("url"),
		ChatID: rec.GetString("chat_id"),
		Secret: rec.GetString("secret"),
	}
}

func decodeIntSlice(raw any) []int {
	if raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case []int:
		return append([]int(nil), v...)
	case []any:
		out := make([]int, 0, len(v))
		for _, item := range v {
			switch num := item.(type) {
			case float64:
				out = append(out, int(num))
			case int:
				out = append(out, num)
			}
		}
		return out
	case types.JSONRaw:
		if len(v) == 0 || string(v) == "null" {
			return nil
		}
		var out []int
		if err := json.Unmarshal(v, &out); err != nil {
			return nil
		}
		return out
	case []byte:
		if len(v) == 0 || string(v) == "null" {
			return nil
		}
		var out []int
		if err := json.Unmarshal(v, &out); err != nil {
			return nil
		}
		return out
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		var out []int
		if err := json.Unmarshal(b, &out); err != nil {
			return nil
		}
		return out
	}
}

func formatTokensCompact(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.2fB", float64(n)/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	default:
		return strconv.FormatInt(n, 10)
	}
}

func formatUSD(v float64) string {
	return formatUSDDisplay(v)
}

func formatMetricValue(metric string, v float64) string {
	if metric == protocol.BudgetMetricCost {
		return formatUSD(v)
	}
	return formatTokensCompact(int64(math.Round(v)))
}

func formatScopeLabel(scope, teamGroup, locale string) string {
	if locale == "en" {
		switch scope {
		case protocol.NotifyScopeGlobal:
			return "Global"
		case protocol.NotifyScopeTeam:
			return "Team (" + teamGroup + ")"
		default:
			return "Personal"
		}
	}
	switch scope {
	case protocol.NotifyScopeGlobal:
		return "全站"
	case protocol.NotifyScopeTeam:
		return "团队（" + teamGroup + "）"
	default:
		return "个人"
	}
}

func formatDeltaPct(cur, prev float64) string {
	if prev <= 0 {
		return ""
	}
	pct := ((cur - prev) / prev) * 100
	sign := "+"
	if pct < 0 {
		sign = ""
	}
	return fmt.Sprintf(" (%s%.1f%%)", sign, pct)
}

func notifyLabel(locale, key string) string {
	if locale == "en" {
		switch key {
		case "scope":
			return "Scope"
		case "tokens":
			return "Total Tokens"
		case "cost":
			return "Estimated Cost"
		case "records":
			return "Records"
		case "cache":
			return "Cache Hit Rate"
		case "top_tools":
			return "Top Tools"
		case "top_models":
			return "Top Models"
		}
		return key
	}
	switch key {
	case "scope":
		return "统计范围"
	case "tokens":
		return "Token 总量"
	case "cost":
		return "估算费用"
	case "records":
		return "记录数"
	case "cache":
		return "缓存命中率"
	case "top_tools":
		return "常用工具"
	case "top_models":
		return "常用模型"
	}
	return key
}

func notifyLine(locale, key, val string) string {
	label := notifyLabel(locale, key)
	if label == key {
		return val
	}
	if locale == "en" {
		return label + ": " + val
	}
	return label + "：" + val
}

func isPeriodCostUnavailable(stats periodStats) bool {
	return stats.kpi.CostUnavailable
}

// --- Device Health Alert Evaluation ---
