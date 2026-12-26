package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"traced/internal/domain"
)

const retentionLockKey int64 = 0x726574656e74696f // "retention" prefix, fits int64

func encodeTags(tags map[string]string) (string, error) {
	if len(tags) == 0 {
		return "{}", nil
	}
	raw, err := json.Marshal(tags)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func decodeTags(raw []byte) (map[string]string, error) {
	if len(raw) == 0 || string(raw) == "{}" || string(raw) == "null" {
		return nil, nil
	}
	var tags map[string]string
	if err := json.Unmarshal(raw, &tags); err != nil {
		return nil, err
	}
	if len(tags) == 0 {
		return nil, nil
	}
	return tags, nil
}

// Upsert stores all spans of one request in a single transaction. Per-trace transaction
// advisory locks are taken in sorted trace-id order to avoid deadlocks; a bulk span upsert
// is followed by a single recomputation of all affected trace summaries.
func (s *Store) Upsert(ctx context.Context, projectID string, spans []domain.Span) error {
	if len(spans) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Deduplicate (trace_id, span_id) within the batch: last occurrence wins. This matches
	// the in-memory store's replacement semantics and avoids ON CONFLICT updating the same
	// row twice in one statement.
	latest := make(map[string]domain.Span, len(spans))
	for _, span := range spans {
		latest[span.TraceID+"\x00"+span.SpanID] = span
	}
	keys := make([]string, 0, len(latest))
	for key := range latest {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	deduped := make([]domain.Span, 0, len(keys))
	traceSet := make(map[string]struct{}, len(keys))
	traceIDs := make([]string, 0, len(keys))
	spanIDs := make([]string, 0, len(keys))
	parentIDs := make([]string, 0, len(keys))
	services := make([]string, 0, len(keys))
	operations := make([]string, 0, len(keys))
	startTimes := make([]int64, 0, len(keys))
	endTimes := make([]int64, 0, len(keys))
	statuses := make([]string, 0, len(keys))
	tags := make([]string, 0, len(keys))
	for _, key := range keys {
		span := latest[key]
		deduped = append(deduped, span)
		traceSet[span.TraceID] = struct{}{}
		encoded, err := encodeTags(span.Tags)
		if err != nil {
			return fmt.Errorf("encode tags: %w", err)
		}
		traceIDs = append(traceIDs, span.TraceID)
		spanIDs = append(spanIDs, span.SpanID)
		parentIDs = append(parentIDs, span.ParentSpanID)
		services = append(services, span.Service)
		operations = append(operations, span.Operation)
		startTimes = append(startTimes, span.StartTime)
		endTimes = append(endTimes, span.EndTime)
		statuses = append(statuses, span.Status)
		tags = append(tags, encoded)
	}
	uniqueTraces := make([]string, 0, len(traceSet))
	for traceID := range traceSet {
		uniqueTraces = append(uniqueTraces, traceID)
	}
	sort.Strings(uniqueTraces)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin ingest transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, traceID := range uniqueTraces {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", projectID+":"+traceID); err != nil {
			return fmt.Errorf("lock trace: %w", err)
		}
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO spans (project_id, trace_id, span_id, parent_span_id, service, operation,
		                   start_time, end_time, status, tags, received_at)
		SELECT $1::text::uuid, t.trace_id, t.span_id, t.parent_span_id, t.service, t.operation,
		       t.start_time, t.end_time, t.status, t.tags::jsonb, now()
		FROM unnest($2::text[], $3::text[], $4::text[], $5::text[], $6::text[],
		            $7::bigint[], $8::bigint[], $9::text[], $10::text[])
		  AS t(trace_id, span_id, parent_span_id, service, operation,
		       start_time, end_time, status, tags)
		ON CONFLICT (project_id, trace_id, span_id) DO UPDATE SET
			parent_span_id = EXCLUDED.parent_span_id,
			service = EXCLUDED.service,
			operation = EXCLUDED.operation,
			start_time = EXCLUDED.start_time,
			end_time = EXCLUDED.end_time,
			status = EXCLUDED.status,
			tags = EXCLUDED.tags,
			received_at = now()
	`, projectID, traceIDs, spanIDs, parentIDs, services, operations, startTimes, endTimes, statuses, tags); err != nil {
		return fmt.Errorf("upsert spans: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		WITH affected AS (
			SELECT unnest($2::text[]) AS trace_id
		),
		s AS (
			SELECT sp.*
			FROM spans sp
			JOIN affected a ON sp.trace_id = a.trace_id
			WHERE sp.project_id = $1::text::uuid
		),
		agg AS (
			SELECT trace_id, count(*)::int AS span_count,
			       bool_or(status = 'error') AS has_error,
			       max(start_time) AS max_start
			FROM s
			GROUP BY trace_id
		),
		root AS (
			SELECT DISTINCT ON (trace_id) trace_id, span_id, service, operation, start_time, end_time
			FROM s
			WHERE parent_span_id = ''
			ORDER BY trace_id, start_time ASC, span_id ASC
		)
		INSERT INTO traces (project_id, trace_id, root_span_id, root_service, root_operation,
		                    start_time, duration_ms, status, span_count, created_at, updated_at)
		SELECT $1::text::uuid, a.trace_id, COALESCE(r.span_id, ''), COALESCE(r.service, ''),
		       COALESCE(r.operation, ''), COALESCE(r.start_time, a.max_start),
		       CASE WHEN r.end_time IS NOT NULL THEN (r.end_time - r.start_time) / 1000000 ELSE 0 END,
		       CASE WHEN a.has_error THEN 'error' ELSE 'ok' END,
		       a.span_count, now(), now()
		FROM agg a
		LEFT JOIN root r USING (trace_id)
		ON CONFLICT (project_id, trace_id) DO UPDATE SET
			root_span_id = EXCLUDED.root_span_id,
			root_service = EXCLUDED.root_service,
			root_operation = EXCLUDED.root_operation,
			start_time = EXCLUDED.start_time,
			duration_ms = EXCLUDED.duration_ms,
			status = EXCLUDED.status,
			span_count = EXCLUDED.span_count,
			updated_at = now()
	`, projectID, uniqueTraces); err != nil {
		return fmt.Errorf("recompute traces: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit ingest transaction: %w", err)
	}
	return nil
}

// List returns trace summaries matching the filter and total matches before the limit.
func (s *Store) List(ctx context.Context, projectID string, cutoff int64, filter domain.ListFilter) ([]domain.TraceSummary, int, error) {
	if err := domain.ValidateListFilter(filter); err != nil {
		return nil, 0, err
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}

	where := []string{"project_id = $1::text::uuid"}
	args := []any{projectID}
	add := func(condition string, value any) {
		args = append(args, value)
		where = append(where, fmt.Sprintf(condition, len(args)))
	}
	if cutoff != domain.NoCutoff {
		add("start_time >= $%d", cutoff)
	}
	if !filter.IncludeIncomplete {
		where = append(where, "root_span_id <> ''")
	}
	if filter.After != nil {
		add("start_time >= $%d", *filter.After)
	}
	if filter.Before != nil {
		add("start_time < $%d", *filter.Before)
	}
	if filter.Service != "" {
		add("root_service = $%d", filter.Service)
	}
	if filter.Status != "" {
		add("status = $%d", filter.Status)
	}
	if filter.MinDurationMs != nil {
		add("duration_ms >= $%d", *filter.MinDurationMs)
	}

	var total int64
	countSQL := "SELECT count(*) FROM traces WHERE " + strings.Join(where, " AND ")
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count traces: %w", err)
	}

	listWhere := append([]string(nil), where...)
	listArgs := append([]any(nil), args...)
	if filter.CursorStart != nil {
		listArgs = append(listArgs, *filter.CursorStart)
		csIdx := len(listArgs)
		listArgs = append(listArgs, filter.CursorID)
		cidIdx := len(listArgs)
		listWhere = append(listWhere, fmt.Sprintf("(start_time < $%d OR (start_time = $%d AND trace_id > $%d))", csIdx, csIdx, cidIdx))
	}
	listArgs = append(listArgs, filter.Limit)
	limitIdx := len(listArgs)
	listSQL := `SELECT trace_id, root_service, root_operation, span_count, duration_ms, start_time, status, root_span_id = ''
		FROM traces WHERE ` + strings.Join(listWhere, " AND ") + fmt.Sprintf(" ORDER BY start_time DESC, trace_id ASC LIMIT $%d", limitIdx)

	rows, err := s.pool.Query(ctx, listSQL, listArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list traces: %w", err)
	}
	defer rows.Close()

	traces := make([]domain.TraceSummary, 0, filter.Limit)
	for rows.Next() {
		var summary domain.TraceSummary
		if err := rows.Scan(&summary.TraceID, &summary.RootService, &summary.RootOperation,
			&summary.SpanCount, &summary.DurationMs, &summary.StartTime, &summary.Status, &summary.Incomplete); err != nil {
			return nil, 0, fmt.Errorf("scan trace summary: %w", err)
		}
		traces = append(traces, summary)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate traces: %w", err)
	}
	return traces, int(total), nil
}

// Get returns one trace with its spans ordered by start_time then span_id ascending.
func (s *Store) Get(ctx context.Context, projectID, traceID string, cutoff int64, includeIncomplete bool) (domain.TraceDetail, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.TraceDetail{}, false, err
	}
	where := []string{"project_id = $1::text::uuid", "trace_id = $2"}
	args := []any{projectID, traceID}
	if cutoff != domain.NoCutoff {
		args = append(args, cutoff)
		where = append(where, fmt.Sprintf("start_time >= $%d", len(args)))
	}
	if !includeIncomplete {
		where = append(where, "root_span_id <> ''")
	}
	var incomplete bool
	err := s.pool.QueryRow(ctx,
		"SELECT root_span_id = '' FROM traces WHERE "+strings.Join(where, " AND "), args...,
	).Scan(&incomplete)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.TraceDetail{}, false, nil
	}
	if err != nil {
		return domain.TraceDetail{}, false, fmt.Errorf("lookup trace: %w", err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT span_id, parent_span_id, service, operation, start_time, end_time, status, tags
		FROM spans
		WHERE project_id = $1::text::uuid AND trace_id = $2
		ORDER BY start_time ASC, span_id ASC
	`, projectID, traceID)
	if err != nil {
		return domain.TraceDetail{}, false, fmt.Errorf("fetch spans: %w", err)
	}
	defer rows.Close()

	spans := make([]domain.Span, 0, 8)
	for rows.Next() {
		var span domain.Span
		var rawTags []byte
		span.TraceID = traceID
		if err := rows.Scan(&span.SpanID, &span.ParentSpanID, &span.Service, &span.Operation,
			&span.StartTime, &span.EndTime, &span.Status, &rawTags); err != nil {
			return domain.TraceDetail{}, false, fmt.Errorf("scan span: %w", err)
		}
		tags, err := decodeTags(rawTags)
		if err != nil {
			return domain.TraceDetail{}, false, fmt.Errorf("decode tags: %w", err)
		}
		span.Tags = tags
		spans = append(spans, span)
	}
	if err := rows.Err(); err != nil {
		return domain.TraceDetail{}, false, fmt.Errorf("iterate spans: %w", err)
	}
	return domain.TraceDetail{TraceID: traceID, Spans: spans, Incomplete: incomplete}, true, nil
}

// Evict removes one project's traces whose start_time anchor is older than cutoff.
func (s *Store) Evict(ctx context.Context, projectID string, cutoff int64) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	tag, err := s.pool.Exec(ctx, "DELETE FROM traces WHERE project_id = $1::text::uuid AND start_time < $2", projectID, cutoff)
	if err != nil {
		return 0, fmt.Errorf("evict expired traces: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// DeleteExpired applies each project's retention policy across the whole database. Only one
// replica sweeps at a time thanks to a session advisory lock; others return 0 immediately.
func (s *Store) DeleteExpired(ctx context.Context, nowUnixNano int64) (int, error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return 0, fmt.Errorf("acquire retention connection: %w", err)
	}
	defer conn.Release()

	var locked bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", retentionLockKey).Scan(&locked); err != nil {
		return 0, fmt.Errorf("acquire retention lock: %w", err)
	}
	if !locked {
		return 0, nil
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", retentionLockKey)
	}()

	rows, err := conn.Query(ctx, "SELECT id::text, retention_seconds FROM projects WHERE retention_seconds IS NOT NULL")
	if err != nil {
		return 0, fmt.Errorf("list retention projects: %w", err)
	}
	type policy struct {
		id        string
		retention *int64
	}
	var policies []policy
	for rows.Next() {
		var p policy
		var seconds int64
		if err := rows.Scan(&p.id, &seconds); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan retention project: %w", err)
		}
		p.retention = &seconds
		policies = append(policies, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("iterate retention projects: %w", err)
	}
	rows.Close()

	removed := 0
	for _, p := range policies {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		cutoff := domain.Cutoff(nowUnixNano, p.retention)
		if cutoff == domain.NoCutoff {
			continue
		}
		tag, err := conn.Exec(ctx, "DELETE FROM traces WHERE project_id = $1::text::uuid AND start_time < $2", p.id, cutoff)
		if err != nil {
			return removed, fmt.Errorf("retention delete for project %s: %w", p.id, err)
		}
		removed += int(tag.RowsAffected())
	}
	return removed, nil
}
