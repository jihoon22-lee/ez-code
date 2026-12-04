package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type sessionPlanItem struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

type sessionPlan struct {
	Revision int64             `json:"revision"`
	Items    []sessionPlanItem `json:"items"`
}

func initPlanTable(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS session_plans (
project TEXT NOT NULL, workspace TEXT NOT NULL, session TEXT NOT NULL,
revision INTEGER NOT NULL, items TEXT NOT NULL, PRIMARY KEY(project,workspace,session))`)
	return err
}

func (r *projectRegistry) readPlan(scope historyContext) (sessionPlan, error) {
	result := sessionPlan{Items: []sessionPlanItem{}}
	var raw []byte
	err := r.db.QueryRow("SELECT revision,items FROM session_plans WHERE project=? AND workspace=? AND session=?", scope.Project, scope.Workspace, scope.Key).Scan(&result.Revision, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return result, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &result.Items)
	}
	return result, err
}

func (r *projectRegistry) writePlan(scope historyContext, plan sessionPlan) (bool, error) {
	raw, err := json.Marshal(plan.Items)
	if err != nil {
		return false, err
	}
	var result sql.Result
	if plan.Revision == 0 {
		result, err = r.db.Exec("INSERT INTO session_plans(project,workspace,session,revision,items) VALUES(?,?,?,1,?) ON CONFLICT(project,workspace,session) DO NOTHING", scope.Project, scope.Workspace, scope.Key, string(raw))
	} else {
		result, err = r.db.Exec("UPDATE session_plans SET revision=revision+1,items=? WHERE project=? AND workspace=? AND session=? AND revision=?", string(raw), scope.Project, scope.Workspace, scope.Key, plan.Revision)
	}
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

type insightTable struct {
	title   string
	columns []string
	rows    [][]string
	empty   string
}

func (v insightTable) render(id string, delta bool) obj {
	if v.rows == nil {
		v.rows = [][]string{}
	}
	path := func(s string) obj { return obj{"@path": s} }
	messages := []obj{}
	if !delta {
		messages = append(messages, obj{"version": "1.0", "createSurface": obj{"surfaceId": id, "catalogId": surfaceCatalogID}},
			obj{"version": "1.0", "updateComponents": obj{"surfaceId": id, "components": []obj{
				{"id": "root", "component": "EzTable", "columns": path("/table/columns"), "rows": path("/table/rows")},
			}}})
		messages = append(messages, obj{"version": "1.0", "updateDataModel": obj{"surfaceId": id, "path": "/table", "value": obj{"columns": v.columns, "rows": v.rows}}})
	} else {
		messages = append(messages, obj{"version": "1.0", "updateDataModel": obj{"surfaceId": id, "path": "/table/rows", "value": v.rows}})
	}
	fallback := v.empty
	if len(v.rows) > 0 {
		lines := make([]string, 0, len(v.rows))
		for _, r := range v.rows {
			lines = append(lines, strings.Join(r, " · "))
		}
		fallback = strings.Join(lines, "\n")
	}
	return obj{"id": id, "title": v.title, "messages": messages, "fallback": fallback, "empty": len(v.rows) == 0}
}

func (s *State) insightRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/sessions/{key}/insights/{kind}", s.sessionInsight)
	mux.HandleFunc("PUT /api/sessions/{key}/plan", s.updatePlan)
	mux.HandleFunc("GET /api/workspaces/{workspace}/insights/{kind}", s.workspaceInsight)
}

func (s *State) updatePlan(w http.ResponseWriter, r *http.Request) {
	var in sessionPlan
	if !input(w, r, &in) {
		return
	}
	if in.Revision < 0 || in.Items == nil || len(in.Items) > 48 {
		http.Error(w, "계획 항목을 확인하세요.", 400)
		return
	}
	for i := range in.Items {
		in.Items[i].Text = strings.TrimSpace(in.Items[i].Text)
		if n := utf8.RuneCountInString(in.Items[i].Text); n == 0 || n > 400 {
			http.Error(w, "항목 설명은 1~400자로 입력하세요.", 400)
			return
		}
	}
	scope, p, _, _, _ := s.historyReady(r.PathValue("key"))
	lock := s.projectLock(scope.Project)
	if p == nil || lock == nil {
		http.NotFound(w, r)
		return
	}
	lock.RLock()
	defer lock.RUnlock()
	if !s.historyCurrent(scope, p) {
		http.Error(w, "세션의 작업 경로 또는 Provider 세대가 변경됐습니다.", http.StatusConflict)
		return
	}
	ok, err := s.registry.writePlan(scope, in)
	if err != nil {
		http.Error(w, "계획을 저장하지 못했습니다.", 500)
		return
	}
	if !ok {
		http.Error(w, "다른 곳에서 계획이 변경됐습니다. 최신 계획을 다시 확인하세요.", 409)
		return
	}
	s.mu.Lock()
	s.emit(scope.Key, "surface", obj{"session": scope.Key, "id": "insight-plan-" + scope.Key})
	s.mu.Unlock()
	in.Revision++
	writeJSON(w, in)
}

func (s *State) sessionInsight(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	scope, p, _, _, online := s.historyReady(r.PathValue("key"))
	if p == nil {
		http.NotFound(w, r)
		return
	}
	var table insightTable
	var plan sessionPlan
	switch kind {
	case "collaboration":
		table = insightTable{title: "세션 협업", columns: []string{"목표", "Provider", "작업 상태"}, empty: "이 세션에 연결된 협업 작업이 없습니다."}
		workflows, err := s.workflows.list(r.Context(), false)
		if err != nil {
			http.Error(w, "협업 내역을 조회할 수 없습니다.", 503)
			return
		}
		for _, wf := range workflows {
			source := wf.Record.Source
			owner := source.Session == scope.Key && source.Project == scope.Project && source.Workspace == scope.Workspace
			for _, task := range wf.Record.Tasks {
				d := task.Destination
				if owner || (task.Session == scope.Key && d.Project == scope.Project && d.Workspace == scope.Workspace) {
					table.rows = append(table.rows, []string{boundedInsight(wf.Record.Goal), d.Provider, task.Status})
					if len(table.rows) >= 48 {
						break
					}
				}
			}
			if len(table.rows) >= 48 {
				break
			}
		}
	case "usage":
		if !p.v2() || !online || !p.manageSessions {
			http.Error(w, "Native 사용량을 조회할 수 없습니다.", 409)
			return
		}
		value, err := p.call(r.Context(), "GET", p.sessionPath(scope.Session), nil)
		if err != nil {
			nativeError(w, err)
			return
		}
		info := object(p.unwrap(value))
		if info["id"] != scope.Session {
			http.Error(w, "세션 소유 범위가 변경됐습니다.", 409)
			return
		}
		table = insightTable{title: "Native 사용량", columns: []string{"항목", "관측값"}, empty: "Native 사용량 기록이 없습니다."}
		tokens := object(info["tokens"])
		for _, field := range []string{"input", "output", "reasoning", "total"} {
			if n, ok := tokens[field].(float64); ok {
				table.rows = append(table.rows, []string{field, strconv.FormatFloat(n, 'f', -1, 64) + " tokens"})
			}
		}
		if n, ok := info["cost"].(float64); ok {
			table.rows = append(table.rows, []string{"Native 비용", strconv.FormatFloat(n, 'f', -1, 64)})
		}
		value, err = p.call(r.Context(), "GET", p.sessionPath(scope.Session)+"/context", nil)
		if err != nil {
			nativeError(w, err)
			return
		}
		if items, ok := p.unwrap(value).([]any); ok {
			table.rows = append(table.rows, []string{"현재 컨텍스트 항목", strconv.Itoa(len(items))})
		}
	case "tasks":
		table = insightTable{title: "하위 Agent·백그라운드 작업", columns: []string{"종류", "작업", "상태"}, empty: "관측된 하위 작업이 없습니다."}
		s.mu.Lock()
		if record := s.executions[scope.Key]; record != nil {
			for _, e := range record.tracker.items() {
				if e.Kind == "job" || e.Kind == "subagent" {
					table.rows = append(table.rows, []string{e.Kind, boundedInsight(e.Title), e.Status})
					if len(table.rows) >= 48 {
						break
					}
				}
			}
		}
		s.mu.Unlock()
	case "tools":
		table = insightTable{title: "도구 실행", columns: []string{"도구", "상태", "출처"}, empty: "관측된 도구 실행이 없습니다."}
		s.mu.Lock()
		if record := s.executions[scope.Key]; record != nil {
			for _, e := range record.tracker.items() {
				if e.Kind == "tool" {
					table.rows = append(table.rows, []string{e.Title, e.Status, e.Source})
					if len(table.rows) >= 48 {
						break
					}
				}
			}
		}
		s.mu.Unlock()
	case "plan":
		table = insightTable{title: "세션 작업 계획", columns: []string{"할 일", "상태"}, empty: "등록된 계획 항목이 없습니다."}
		var err error
		plan, err = s.registry.readPlan(scope)
		if err != nil {
			http.Error(w, "계획을 읽을 수 없습니다.", 500)
			return
		}
		for _, item := range plan.Items {
			status := "예정"
			if item.Done {
				status = "완료"
			}
			table.rows = append(table.rows, []string{item.Text, status})
		}
	case "todo":
		table = insightTable{title: "Native 할 일", columns: []string{"할 일", "상태", "우선순위"}, empty: "Native에 등록된 할 일이 없습니다."}
		switch {
		case p.v2():
			table.empty = "이 Provider 버전에는 Native 할 일 조회 API가 없습니다."
		case !online:
			table.empty = "Provider가 오프라인입니다."
		default:
			scoped := p.inWorkspace(scope.Project, Workspace{ID: scope.Workspace, Directory: scope.Directory})
			res, err := scoped.call(r.Context(), "GET", scoped.sessionPath(scope.Session)+"/todo", nil)
			if err != nil {
				nativeError(w, err)
				return
			}
			rows, ok := res.([]any)
			if !ok {
				http.Error(w, "Native 할 일 형식을 확인할 수 없습니다.", 502)
				return
			}
			for _, v := range rows[:min(len(rows), 48)] {
				item := object(v)
				table.rows = append(table.rows, []string{boundedInsight(str(item["content"])), str(item["status"]), str(item["priority"])})
			}
		}
	default:
		http.NotFound(w, r)
		return
	}
	if !s.historyCurrent(scope, p) {
		http.Error(w, "세션의 작업 경로 또는 Provider 세대가 변경됐습니다.", http.StatusConflict)
		return
	}
	out := table.render("insight-"+kind+"-"+scope.Key, r.URL.Query().Get("delta") == "1")
	if kind == "plan" {
		out["plan"] = plan
	}
	writeJSON(w, out)
}

func boundedInsight(text string) string {
	if utf8.RuneCountInString(text) <= 400 {
		return text
	}
	return string([]rune(text)[:399]) + "…"
}

func (s *State) workspaceInsight(w http.ResponseWriter, r *http.Request) {
	_, work, release, ok := s.acquireWorkspace(w, r)
	if !ok {
		return
	}
	defer release()
	kind := r.PathValue("kind")
	var table insightTable
	switch kind {
	case "performance":
		table = insightTable{title: "Daemon 성능", columns: []string{"측정 항목", "값"}}
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		s.mu.Lock()
		sessions, events := len(s.sessions), len(s.history)
		s.mu.Unlock()
		table.rows = [][]string{{"사용 중인 Go 힙", fmt.Sprintf("%.1f MiB", float64(mem.HeapAlloc)/(1<<20))}, {"Goroutine", strconv.Itoa(runtime.NumGoroutine())}, {"전체 세션", strconv.Itoa(sessions)}, {"재생 버퍼 이벤트", strconv.Itoa(events)}}
	case "git":
		table = insightTable{title: "Git 변경 요약", columns: []string{"변경 위치", "변경 종류", "파일 수"}, empty: "관측된 Git 변경이 없습니다."}
		root, err := openWorkspaceRoot(work.Directory)
		if err != nil {
			gitUnavailable(w, err)
			return
		}
		defer root.Close()
		ctx, cancel := context.WithTimeout(r.Context(), gitReadTimeout)
		defer cancel()
		g, found, err := discoverGit(ctx, root)
		if err != nil {
			gitUnavailable(w, err)
			return
		}
		if !found {
			table.empty = "이 작업 경로에 Git 저장소가 없습니다."
			break
		}
		status, err := g.status(ctx)
		if err != nil {
			gitUnavailable(w, err)
			return
		}
		counts := map[[2]string]int{}
		for _, change := range status.Changes {
			if change.Staged != "" {
				counts[[2]string{"스테이징됨", change.Staged}]++
			}
			if change.Unstaged != "" {
				counts[[2]string{"작업 트리", change.Unstaged}]++
			}
		}
		for key, n := range counts {
			table.rows = append(table.rows, []string{key[0], key[1], strconv.Itoa(n)})
		}
		slices.SortFunc(table.rows, func(a, b []string) int { return slices.Compare(a, b) })
		if status.Truncated {
			table.rows = append(table.rows, []string{"조회 제한", "일부 결과", "—"})
		}
	default:
		http.NotFound(w, r)
		return
	}
	id := "insight-" + kind + "-" + work.ID
	delta := r.URL.Query().Get("delta") == "1"
	if r.URL.Query().Get("presentation") == "panel" {
		out := obj{"id": id, "title": table.title, "empty": len(table.rows) == 0, "fallback": table.empty, "catalogView": "panel", "messages": []obj{}}
		if len(table.rows) > 0 {
			doc := surfaceDocument{Kind: "panel", Title: table.title, Layout: "row", Fallback: table.title}
			if kind == "performance" {
				for _, row := range table.rows {
					doc.Blocks = append(doc.Blocks, surfaceBlock{Kind: "metric", Label: row[0], Text: row[1]})
				}
			} else {
				block := surfaceBlock{Kind: "comparison", Label: "변경 파일 수"}
				for _, row := range table.rows {
					if n, err := strconv.ParseFloat(row[2], 64); err == nil {
						block.Points = append(block.Points, surfacePoint{Label: row[0] + " · " + row[1], Value: &n})
					} else {
						doc.Blocks = append(doc.Blocks, surfaceBlock{Kind: "status", Label: row[0], Text: row[1]})
					}
				}
				if len(block.Points) > 0 {
					doc.Blocks = append(doc.Blocks, block)
				}
			}
			// Workspace status can change its set of groups. Send its small graph
			// on each read. The performance layout has four stable metric slots.
			messages := generatedSurfaceMessages(id, doc, false)
			if delta && kind == "performance" {
				messages = messages[2:]
			}
			out["messages"], out["fallback"] = messages, table.title
		}
		writeJSON(w, out)
		return
	}
	writeJSON(w, table.render(id, delta))
}
