// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

const (
	recallBenchAgent      = "test-agent"
	recallBenchUser       = "alice"
	recallBenchStoredPast = 20
	recallBenchEntryBytes = 200
	recallBenchRowBytes   = 120
)

var (
	recallBenchPastCounts = []int{0, 1, 8, 20}
	recallBenchLengths    = []int{10, 100, 1000}
	recallBenchNoteCounts = []int{0, 50, 200}
)

type recallBenchDB struct {
	db         *dbutil.DB
	sessionIDs []string
	msgBytes   map[string]int64
	msgRows    map[string]int64
	userBytes  map[string]int64
	userRows   map[string]int64
}

type recallBenchFixtures struct {
	owner *testing.B
	dir   string
	dbs   map[int]*recallBenchDB
}

func newRecallBenchFixtures(b *testing.B) *recallBenchFixtures {
	b.Helper()
	if testing.Short() {
		b.Skip("recall benchmarks build SQLite fixtures of up to 60 MB")
	}
	return &recallBenchFixtures{owner: b, dir: b.TempDir(), dbs: map[int]*recallBenchDB{}}
}

type recallBenchVocab struct {
	words []string
	zipf  *rand.Zipf
}

func newRecallBenchVocab() *recallBenchVocab {
	r := rand.New(rand.NewPCG(1, 2))
	syllables := []string{"ka", "lo", "mir", "tes", "van", "dor", "pel", "su", "rin", "gat", "bo", "nex", "qua", "fil", "tor", "mea", "zan", "cul", "ver", "hop"}
	seen := map[string]bool{}
	var words []string
	for len(words) < 4000 {
		var w strings.Builder
		for range 2 + r.IntN(3) {
			w.WriteString(syllables[r.IntN(len(syllables))])
		}
		if !seen[w.String()] {
			seen[w.String()] = true
			words = append(words, w.String())
		}
	}
	return &recallBenchVocab{words: words, zipf: rand.NewZipf(r, 1.1, 2, uint64(len(words)-1))}
}

func (v *recallBenchVocab) text(size, wordsPerLine int) string {
	var b strings.Builder
	for n := 0; b.Len() < size; n++ {
		switch {
		case n == 0:
		case wordsPerLine > 0 && n%wordsPerLine == 0:
			b.WriteByte('\n')
		default:
			b.WriteByte(' ')
		}
		b.WriteString(v.words[v.zipf.Uint64()])
	}
	return b.String()
}

func recallBenchConversation(r *rand.Rand, v *recallBenchVocab, length int, at time.Time) []session.Message {
	msgs := make([]session.Message, 0, length)
	for i := 0; len(msgs) < length; i++ {
		stamp := at.Add(time.Duration(len(msgs)) * time.Second)
		callID := fmt.Sprintf("call-%d", i/6)
		switch i % 6 {
		case 0, 4:
			msgs = append(msgs, session.Message{Role: "user", Content: v.text(180+r.IntN(60), 20), Timestamp: stamp})
		case 1:
			msgs = append(msgs, session.Message{Role: "assistant", Timestamp: stamp, ToolCalls: []session.ToolCall{{
				ID: callID, Name: "web_search", Arguments: `{"query":"` + v.text(120, 0) + `"}`,
			}}})
		case 2:
			msgs = append(msgs, session.Message{
				Role: "tool", Content: `{"results":"` + v.text(5000+r.IntN(15000), 0) + `"}`, Timestamp: stamp,
				ToolCallResult: session.ToolCallResult{ToolCallID: callID, ToolName: "web_search"},
			})
		default:
			msgs = append(msgs, session.Message{Role: "assistant", Content: v.text(1000+r.IntN(1000), 18), Timestamp: stamp})
		}
	}
	return msgs
}

func (f *recallBenchFixtures) forLength(b *testing.B, length int) *recallBenchDB {
	b.Helper()
	if fx, ok := f.dbs[length]; ok {
		return fx
	}
	db, err := dbutil.OpenSQLiteFile(filepath.Join(f.dir, fmt.Sprintf("sessions-%d.db", length)), slog.New(slog.DiscardHandler))
	if err != nil {
		b.Fatal(err)
	}
	f.owner.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	sessions := session.NewSQLStore(db)
	if err := sessions.Migrate(ctx); err != nil {
		b.Fatal(err)
	}
	if err := agentmemory.NewSQLStore(db).Migrate(ctx); err != nil {
		b.Fatal(err)
	}
	r := rand.New(rand.NewPCG(uint64(length), 7))
	v := newRecallBenchVocab()
	fx := &recallBenchDB{db: db, msgBytes: map[string]int64{}, msgRows: map[string]int64{},
		userBytes: map[string]int64{}, userRows: map[string]int64{}}
	start := time.Now().Add(-30 * 24 * time.Hour)
	for i := range recallBenchStoredPast {
		id := idgen.New()
		if err := sessions.Create(ctx, &session.Session{
			AppName: recallBenchAgent, UserID: recallBenchUser, SessionID: id,
			Messages: recallBenchConversation(r, v, length, start.Add(time.Duration(i)*time.Hour)),
		}); err != nil {
			b.Fatal(err)
		}
		fx.sessionIDs = append(fx.sessionIDs, id)
	}
	recallBenchSizes(b, db, `SELECT session_id, COUNT(*), SUM(LENGTH(message)) FROM session_messages GROUP BY session_id`, fx.msgRows, fx.msgBytes)
	recallBenchSizes(b, db, `SELECT session_id, COUNT(*), SUM(LENGTH(message)) FROM session_messages
		WHERE substr(message, 1, 15) = '{"Role":"user",' GROUP BY session_id`, fx.userRows, fx.userBytes)
	f.dbs[length] = fx
	return fx
}

func recallBenchSizes(b *testing.B, db *dbutil.DB, query string, rowsOut, bytesOut map[string]int64) {
	b.Helper()
	rows, err := db.QueryContext(context.Background(), query)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			id          string
			count, size int64
		)
		if err := rows.Scan(&id, &count, &size); err != nil {
			b.Fatal(err)
		}
		rowsOut[id], bytesOut[id] = count, size
	}
	if err := rows.Err(); err != nil {
		b.Fatal(err)
	}
}

type countingSessions struct {
	session.Store
	coldDB   *dbutil.DB
	fx       *recallBenchDB
	queries  atomic.Int64
	msgRows  atomic.Int64
	dbBytes  atomic.Int64
	heapMsgs atomic.Int64
}

func (c *countingSessions) Get(ctx context.Context, appName, userID, sessionID string) (*session.Session, error) {
	store := c.Store
	c.queries.Add(1)
	c.dbBytes.Add(recallBenchRowBytes)
	if c.coldDB != nil {
		store = session.NewSQLStore(c.coldDB)
		c.queries.Add(1)
		c.msgRows.Add(c.fx.msgRows[sessionID])
		c.dbBytes.Add(c.fx.msgBytes[sessionID])
	}
	sess, err := store.Get(ctx, appName, userID, sessionID)
	if sess != nil {
		c.heapMsgs.Add(int64(len(sess.Messages)))
	}
	return sess, err
}

func (c *countingSessions) UserMessages(ctx context.Context, appName, userID, sessionID string) ([]session.Message, error) {
	loader, ok := c.Store.(userMessageLoader)
	if !ok {
		return nil, fmt.Errorf("session store %T cannot load user messages alone", c.Store)
	}
	c.queries.Add(1)
	c.msgRows.Add(c.fx.userRows[sessionID])
	c.dbBytes.Add(c.fx.userBytes[sessionID])
	msgs, err := loader.UserMessages(ctx, appName, userID, sessionID)
	c.heapMsgs.Add(int64(len(msgs)))
	return msgs, err
}

type countingMemory struct {
	agentmemory.Store
	queries atomic.Int64
	writes  atomic.Int64
	dbBytes atomic.Int64
}

func (c *countingMemory) Settings(ctx context.Context, userID string) (agentmemory.UserSettings, error) {
	c.queries.Add(1)
	return c.Store.Settings(ctx, userID)
}

func (c *countingMemory) ListLive(ctx context.Context, scope agentmemory.Scope, agentName string, now time.Time) ([]agentmemory.Entry, error) {
	c.queries.Add(1)
	entries, err := c.Store.ListLive(ctx, scope, agentName, now)
	for _, e := range entries {
		c.dbBytes.Add(int64(len(e.Content) + len(e.ID) + len(e.ContentHash) + len(e.AuthorID) + len(e.SourceSessionID) + len(e.SourceTaskID) + recallBenchEntryBytes))
	}
	return entries, err
}

func (c *countingMemory) UserSessions(ctx context.Context, q agentmemory.SessionQuery) ([]agentmemory.Watermark, error) {
	c.queries.Add(1)
	ws, err := c.Store.UserSessions(ctx, q)
	c.dbBytes.Add(int64(len(ws)) * recallBenchRowBytes)
	return ws, err
}

func (c *countingMemory) MarkUsed(ctx context.Context, scope agentmemory.Scope, ids []string, at time.Time) error {
	c.writes.Add(1)
	return c.Store.MarkUsed(ctx, scope, ids, at)
}

type recallBench struct {
	agent    *Agent
	handle   *agentmemory.Handle
	sessions *countingSessions
	memory   *countingMemory
	query    string
}

type recallBenchCase struct {
	cold                bool
	past, length, notes int
}

func (c recallBenchCase) String() string {
	cache := "warm"
	if c.cold {
		cache = "cold"
	}
	return fmt.Sprintf("%s/past=%d/msgs=%d/notes=%d", cache, c.past, c.length, c.notes)
}

func recallBenchCases(withNotes, warmAndCold bool) []recallBenchCase {
	noteCounts, modes := []int{0}, []bool{false}
	if withNotes {
		noteCounts = recallBenchNoteCounts
	}
	if warmAndCold {
		modes = []bool{false, true}
	}
	var out []recallBenchCase
	for _, cold := range modes {
		for _, past := range recallBenchPastCounts {
			for _, length := range recallBenchLengths {
				if past == 0 && (length != recallBenchLengths[0] || cold) {
					continue
				}
				for _, notes := range noteCounts {
					out = append(out, recallBenchCase{cold: cold, past: past, length: length, notes: notes})
				}
			}
		}
	}
	return out
}

func (f *recallBenchFixtures) bench(b *testing.B, c recallBenchCase) *recallBench {
	b.Helper()
	fx := f.forLength(b, c.length)
	ctx := context.Background()
	for _, stmt := range []string{`DELETE FROM agent_memory_watermarks`, `DELETE FROM agent_memories`, `DELETE FROM agent_memory_audit`} {
		if _, err := fx.db.ExecContext(ctx, stmt); err != nil {
			b.Fatal(err)
		}
	}
	memStore := &countingMemory{Store: agentmemory.NewSQLStore(fx.db)}
	memory := agentmemory.NewService(memStore, slog.New(slog.DiscardHandler))
	seen := time.Now().Add(-time.Hour)
	for i := range c.past {
		if err := memory.Watermarks().TouchSession(ctx, agentmemory.Watermark{
			SessionID: fx.sessionIDs[i], AgentName: recallBenchAgent, UserID: recallBenchUser, SessionUserID: recallBenchUser,
			LastSeenAt: seen.Add(-time.Duration(i) * time.Minute),
		}); err != nil {
			b.Fatal(err)
		}
	}
	v := newRecallBenchVocab()
	writer := memory.ForUser(ctx, recallBenchUser, recallBenchAgent, agentmemory.Config{}, agentmemory.Source{SessionID: "seed"})
	for i := range c.notes {
		if _, _, err := writer.Add(ctx, agentmemory.KindFact, v.text(70+i%20, 0)); err != nil {
			b.Fatalf("note %d: %v", i, err)
		}
	}
	agent, _, _ := newTestAgent()
	svc := agent.svc.(*mockServices)
	sessions := &countingSessions{Store: session.NewSQLStore(fx.db), fx: fx}
	if c.cold {
		sessions.coldDB = fx.db
	}
	svc.sessions = sessions
	svc.agentMemory = memory
	h := memory.ForUser(ctx, recallBenchUser, recallBenchAgent, agentmemory.Config{}, agentmemory.Source{SessionID: idgen.New()})
	rb := &recallBench{agent: agent, handle: h, sessions: sessions, memory: memStore, query: v.text(200, 0)}
	if !c.cold {
		agent.pastConversationsLogged(ctx, h, slog.New(slog.DiscardHandler))
	}
	rb.reset()
	return rb
}

func (rb *recallBench) reset() {
	for _, c := range []*atomic.Int64{&rb.sessions.queries, &rb.sessions.msgRows, &rb.sessions.dbBytes, &rb.sessions.heapMsgs,
		&rb.memory.queries, &rb.memory.writes, &rb.memory.dbBytes} {
		c.Store(0)
	}
}

func (rb *recallBench) report(b *testing.B) {
	n := float64(b.N)
	b.ReportMetric(float64(rb.sessions.queries.Load()+rb.memory.queries.Load())/n, "reads/op")
	b.ReportMetric(float64(rb.memory.writes.Load())/n, "writes/op")
	b.ReportMetric(float64(rb.sessions.dbBytes.Load()+rb.memory.dbBytes.Load())/n/1024, "dbKB/op")
	b.ReportMetric(float64(rb.sessions.msgRows.Load())/n, "msgrows/op")
	b.ReportMetric(float64(rb.sessions.heapMsgs.Load())/n, "msgs/op")
}

func BenchmarkRecallForMessage(b *testing.B) {
	fixtures := newRecallBenchFixtures(b)
	logger := slog.New(slog.DiscardHandler)
	for _, c := range recallBenchCases(true, true) {
		b.Run(c.String(), func(b *testing.B) {
			rb := fixtures.bench(b, c)
			ctx := context.Background()
			sess := &session.Session{}
			b.ReportAllocs()
			for b.Loop() {
				rb.agent.recallForMessage(ctx, rb.handle, memoryNotes(ctx, rb.handle), sess, rb.query, logger)
			}
			rb.report(b)
		})
	}
}

func BenchmarkPastConversations(b *testing.B) {
	fixtures := newRecallBenchFixtures(b)
	logger := slog.New(slog.DiscardHandler)
	for _, c := range recallBenchCases(false, true) {
		b.Run(c.String(), func(b *testing.B) {
			rb := fixtures.bench(b, c)
			ctx := context.Background()
			b.ReportAllocs()
			for b.Loop() {
				rb.agent.pastConversationsLogged(ctx, rb.handle, logger)
			}
			rb.report(b)
		})
	}
}

func BenchmarkMemoryRecallNotes(b *testing.B) {
	fixtures := newRecallBenchFixtures(b)
	for _, notes := range recallBenchNoteCounts {
		b.Run(fmt.Sprintf("notes=%d", notes), func(b *testing.B) {
			rb := fixtures.bench(b, recallBenchCase{length: recallBenchLengths[0], notes: notes})
			ctx := context.Background()
			text := typedUserText(rb.query)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := rb.handle.Recall(ctx, text, nil); err != nil {
					b.Fatal(err)
				}
			}
			rb.report(b)
		})
	}
}

func BenchmarkMatchPassages(b *testing.B) {
	fixtures := newRecallBenchFixtures(b)
	for _, c := range recallBenchCases(false, false) {
		if c.past == 0 {
			continue
		}
		b.Run(fmt.Sprintf("past=%d/msgs=%d", c.past, c.length), func(b *testing.B) {
			rb := fixtures.bench(b, c)
			said, ok := rb.agent.pastConversationsLogged(context.Background(), rb.handle, slog.New(slog.DiscardHandler))
			if !ok {
				b.Fatal("past conversations not loaded")
			}
			text := typedUserText(rb.query)
			limit := rb.handle.RecallLimit()
			b.ReportMetric(float64(len(said)), "turns")
			b.ReportAllocs()
			for b.Loop() {
				rb.handle.MatchPassages(text, said, limit)
			}
		})
	}
}

func BenchmarkMemoryDigest(b *testing.B) {
	fixtures := newRecallBenchFixtures(b)
	logger := slog.New(slog.DiscardHandler)
	for _, notes := range recallBenchNoteCounts {
		b.Run(fmt.Sprintf("notes=%d", notes), func(b *testing.B) {
			rb := fixtures.bench(b, recallBenchCase{length: recallBenchLengths[0], notes: notes})
			ctx := context.Background()
			b.ReportAllocs()
			for b.Loop() {
				sessionMemoryDigest(ctx, rb.handle, memoryNotes(ctx, rb.handle), &session.Session{}, true, logger)
			}
			rb.report(b)
		})
	}
}

func BenchmarkMemoryDigestStored(b *testing.B) {
	fixtures := newRecallBenchFixtures(b)
	logger := slog.New(slog.DiscardHandler)
	for _, notes := range recallBenchNoteCounts {
		b.Run(fmt.Sprintf("notes=%d", notes), func(b *testing.B) {
			rb := fixtures.bench(b, recallBenchCase{length: recallBenchLengths[0], notes: notes})
			ctx := context.Background()
			sess := &session.Session{}
			sessionMemoryDigest(ctx, rb.handle, memoryNotes(ctx, rb.handle), sess, true, logger)
			rb.reset()
			b.ReportAllocs()
			for b.Loop() {
				sessionMemoryDigest(ctx, rb.handle, memoryNotes(ctx, rb.handle), sess, true, logger)
			}
			rb.report(b)
		})
	}
}
