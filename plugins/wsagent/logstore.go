package wsagent

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/roundjob/roundjob/pkg/plugin"
)

const truncationMarkerLine = "[roundjob] log truncated: output exceeded size limit"

type storedChunk struct {
	Seq      int64  `json:"seq"`
	FromLine int    `json:"fromLine"`
	ToLine   int    `json:"toLine"`
	Content  string `json:"content"`
}

type logMeta struct {
	TotalBytes int64
	TotalLines int
	Truncated  bool
	Ended      bool
	Status     string
}

type appendOutcome struct {
	Accepted bool
	Lines    []string
	FromLine int
	ToLine   int
}

type logStore struct {
	db          *pgxpool.Pool
	rdb         *redis.Client
	maxLogBytes int64
	ttl         time.Duration
}

func newLogStore(db *pgxpool.Pool, rdb *redis.Client, maxLogBytes int64, retentionDays int) *logStore {
	if maxLogBytes <= 0 {
		maxLogBytes = 2 * 1024 * 1024
	}
	if retentionDays <= 0 {
		retentionDays = 14
	}
	return &logStore{
		db:          db,
		rdb:         rdb,
		maxLogBytes: maxLogBytes,
		ttl:         time.Duration(retentionDays) * 24 * time.Hour,
	}
}

func redisLogChunksKey(logID int64) string { return fmt.Sprintf("wsagent:log:%d:chunks", logID) }
func redisLogMetaKey(logID int64) string   { return fmt.Sprintf("wsagent:log:%d:meta", logID) }
func redisLogSeqsKey(logID int64) string   { return fmt.Sprintf("wsagent:log:%d:seqs", logID) }

func (s *logStore) AppendBatch(ctx context.Context, logID, seq int64, lines []string) (appendOutcome, error) {
	if len(lines) == 0 {
		return appendOutcome{}, nil
	}
	if s.db != nil {
		return s.appendPG(ctx, logID, seq, lines)
	}
	return s.appendRedis(ctx, logID, seq, lines)
}

func (s *logStore) appendPG(ctx context.Context, logID, seq int64, lines []string) (appendOutcome, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return appendOutcome{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `INSERT INTO p_wsagent_log_meta(log_id) VALUES ($1) ON CONFLICT (log_id) DO NOTHING`, logID); err != nil {
		return appendOutcome{}, err
	}
	var totalBytes int64
	var totalLines int
	var truncated bool
	if err := tx.QueryRow(ctx, `SELECT total_bytes, total_lines, truncated FROM p_wsagent_log_meta WHERE log_id=$1 FOR UPDATE`, logID).
		Scan(&totalBytes, &totalLines, &truncated); err != nil {
		return appendOutcome{}, err
	}
	if truncated {
		return appendOutcome{}, tx.Commit(ctx)
	}

	effLines, addBytes, nowTruncated := clipLinesToCap(lines, totalBytes, s.maxLogBytes)
	if len(effLines) == 0 {
		return appendOutcome{}, tx.Commit(ctx)
	}
	fromLine := totalLines + 1
	toLine := totalLines + len(effLines)
	content := strings.Join(effLines, "\n")

	tag, err := tx.Exec(ctx, `INSERT INTO p_wsagent_log_chunks(log_id, seq, from_line, to_line, content)
		VALUES ($1,$2,$3,$4,$5) ON CONFLICT (log_id, seq) DO NOTHING`, logID, seq, fromLine, toLine, content)
	if err != nil {
		return appendOutcome{}, err
	}
	if tag.RowsAffected() == 0 {
		return appendOutcome{}, tx.Commit(ctx)
	}
	if _, err := tx.Exec(ctx, `UPDATE p_wsagent_log_meta
		SET total_bytes=$2, total_lines=$3, truncated=$4, updated_at=now()
		WHERE log_id=$1`, logID, totalBytes+addBytes, toLine, nowTruncated); err != nil {
		return appendOutcome{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return appendOutcome{}, err
	}
	return appendOutcome{Accepted: true, Lines: effLines, FromLine: fromLine, ToLine: toLine}, nil
}

func (s *logStore) appendRedis(ctx context.Context, logID, seq int64, lines []string) (appendOutcome, error) {
	if s.rdb == nil {
		return appendOutcome{}, nil
	}
	seqStr := strconv.FormatInt(seq, 10)
	added, err := s.rdb.SAdd(ctx, redisLogSeqsKey(logID), seqStr).Result()
	if err != nil {
		return appendOutcome{}, err
	}
	_ = s.rdb.Expire(ctx, redisLogSeqsKey(logID), s.ttl).Err()
	if added == 0 {
		return appendOutcome{}, nil
	}

	meta, err := s.readMetaRedis(ctx, logID)
	if err != nil {
		return appendOutcome{}, err
	}
	if meta.Truncated {
		return appendOutcome{}, nil
	}
	effLines, addBytes, nowTruncated := clipLinesToCap(lines, meta.TotalBytes, s.maxLogBytes)
	if len(effLines) == 0 {
		return appendOutcome{}, nil
	}
	fromLine := meta.TotalLines + 1
	toLine := meta.TotalLines + len(effLines)
	chunkRaw, err := json.Marshal(storedChunk{
		Seq:      seq,
		FromLine: fromLine,
		ToLine:   toLine,
		Content:  strings.Join(effLines, "\n"),
	})
	if err != nil {
		return appendOutcome{}, err
	}

	_, err = s.rdb.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.RPush(ctx, redisLogChunksKey(logID), chunkRaw)
		pipe.Expire(ctx, redisLogChunksKey(logID), s.ttl)
		pipe.HSet(ctx, redisLogMetaKey(logID),
			"totalBytes", meta.TotalBytes+addBytes,
			"totalLines", toLine,
			"truncated", strconv.FormatBool(nowTruncated),
		)
		pipe.Expire(ctx, redisLogMetaKey(logID), s.ttl)
		return nil
	})
	if err != nil {
		return appendOutcome{}, err
	}
	return appendOutcome{Accepted: true, Lines: effLines, FromLine: fromLine, ToLine: toLine}, nil
}

func (s *logStore) MarkEnded(ctx context.Context, logID int64, status string, when time.Time) error {
	if when.IsZero() {
		when = time.Now().UTC()
	} else {
		when = when.UTC()
	}
	if s.db != nil {
		_, err := s.db.Exec(ctx, `INSERT INTO p_wsagent_log_meta(log_id, ended, status, ended_at, updated_at)
			VALUES ($1, TRUE, $2, $3, $3)
			ON CONFLICT (log_id) DO UPDATE
			SET ended=TRUE,
			    status=CASE WHEN p_wsagent_log_meta.ended THEN p_wsagent_log_meta.status ELSE EXCLUDED.status END,
			    ended_at=COALESCE(p_wsagent_log_meta.ended_at, EXCLUDED.ended_at),
			    updated_at=EXCLUDED.updated_at`, logID, status, when)
		return err
	}
	if s.rdb == nil {
		return nil
	}
	alreadyEnded, _ := s.rdb.HGet(ctx, redisLogMetaKey(logID), "ended").Result()
	fields := map[string]any{"ended": "true"}
	if alreadyEnded != "true" {
		fields["status"] = status
	}
	_, err := s.rdb.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.HSet(ctx, redisLogMetaKey(logID), fields)
		pipe.Expire(ctx, redisLogMetaKey(logID), s.ttl)
		return nil
	})
	return err
}

func (s *logStore) ReadChunks(ctx context.Context, logID int64, fromLine int) ([]storedChunk, logMeta, error) {
	if fromLine <= 0 {
		fromLine = 1
	}
	if s.db != nil {
		var meta logMeta
		err := s.db.QueryRow(ctx, `SELECT total_bytes, total_lines, truncated, ended, status FROM p_wsagent_log_meta WHERE log_id=$1`, logID).
			Scan(&meta.TotalBytes, &meta.TotalLines, &meta.Truncated, &meta.Ended, &meta.Status)
		if err != nil && err != pgx.ErrNoRows {
			return nil, logMeta{}, err
		}
		rows, err := s.db.Query(ctx, `SELECT seq, from_line, to_line, content FROM p_wsagent_log_chunks
			WHERE log_id=$1 AND to_line >= $2 ORDER BY seq ASC`, logID, fromLine)
		if err != nil {
			return nil, meta, err
		}
		defer rows.Close()
		var out []storedChunk
		for rows.Next() {
			var c storedChunk
			if err := rows.Scan(&c.Seq, &c.FromLine, &c.ToLine, &c.Content); err != nil {
				return nil, meta, err
			}
			out = append(out, c)
		}
		return out, meta, rows.Err()
	}

	meta, err := s.readMetaRedis(ctx, logID)
	if err != nil {
		return nil, logMeta{}, err
	}
	raws, err := s.rdb.LRange(ctx, redisLogChunksKey(logID), 0, -1).Result()
	if err != nil && err != redis.Nil {
		return nil, meta, err
	}
	var out []storedChunk
	for _, r := range raws {
		var c storedChunk
		if json.Unmarshal([]byte(r), &c) != nil {
			continue
		}
		if c.ToLine >= fromLine {
			out = append(out, c)
		}
	}
	return out, meta, nil
}

func (s *logStore) FetchChunk(ctx context.Context, logID int64, fromLine int) (plugin.LogChunk, error) {
	if fromLine <= 0 {
		fromLine = 1
	}
	chunks, meta, err := s.ReadChunks(ctx, logID, fromLine)
	if err != nil {
		return plugin.LogChunk{}, err
	}
	var lines []string
	maxLine := fromLine - 1
	for _, c := range chunks {
		part := sliceChunkFromLine(c, fromLine)
		if len(part) > 0 {
			lines = append(lines, part...)
		}
		if c.ToLine > maxLine {
			maxLine = c.ToLine
		}
	}
	content := ""
	if len(lines) > 0 {
		content = strings.Join(lines, "\n") + "\n"
	}
	if maxLine < meta.TotalLines && len(chunks) == 0 {
		maxLine = meta.TotalLines
	}
	return plugin.LogChunk{
		FromLineNum: fromLine,
		ToLineNum:   maxLine,
		LogContent:  content,
		IsEnd:       meta.Ended,
	}, nil
}

func (s *logStore) CleanupExpiredLogs(ctx context.Context, cutoff time.Time) (int64, error) {
	if s.db == nil {
		return 0, nil
	}
	c := cutoff.UTC()
	if _, err := s.db.Exec(ctx, `DELETE FROM p_wsagent_log_chunks c
		USING p_wsagent_log_meta m
		WHERE c.log_id = m.log_id AND m.updated_at < $1`, c); err != nil {
		return 0, err
	}
	tag, err := s.db.Exec(ctx, `DELETE FROM p_wsagent_log_meta WHERE updated_at < $1`, c)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s *logStore) readMetaRedis(ctx context.Context, logID int64) (logMeta, error) {
	if s.rdb == nil {
		return logMeta{}, nil
	}
	vals, err := s.rdb.HGetAll(ctx, redisLogMetaKey(logID)).Result()
	if err != nil {
		return logMeta{}, err
	}
	var m logMeta
	if v := vals["totalBytes"]; v != "" {
		m.TotalBytes, _ = strconv.ParseInt(v, 10, 64)
	}
	if v := vals["totalLines"]; v != "" {
		m.TotalLines, _ = strconv.Atoi(v)
	}
	m.Truncated = vals["truncated"] == "true"
	m.Ended = vals["ended"] == "true"
	m.Status = vals["status"]
	return m, nil
}

func sliceChunkFromLine(c storedChunk, fromLine int) []string {
	if c.Content == "" {
		return nil
	}
	all := strings.Split(c.Content, "\n")
	if fromLine <= c.FromLine {
		return all
	}
	offset := fromLine - c.FromLine
	if offset >= len(all) {
		return nil
	}
	return all[offset:]
}

func clipLinesToCap(lines []string, currentBytes, maxBytes int64) ([]string, int64, bool) {
	if maxBytes <= 0 {
		var b int64
		for _, l := range lines {
			b += int64(len(l)) + 1
		}
		return lines, b, false
	}
	var out []string
	var added int64
	for _, l := range lines {
		lineCost := int64(len(l)) + 1
		if currentBytes+added+lineCost > maxBytes {
			out = append(out, truncationMarkerLine)
			added += int64(len(truncationMarkerLine)) + 1
			return out, added, true
		}
		out = append(out, l)
		added += lineCost
	}
	return out, added, false
}
