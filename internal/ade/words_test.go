package ade

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The web has the same list for its own texts (web/src/lib/words.test.ts).
var oldWords = []struct {
	word *regexp.Regexp
	now  string
}{
	// 작업 is what the user writes down and hands out (internal/tasks), not a run.
	{regexp.MustCompile(`(활성|(실행|진행) 중인|영향(을 )?받는) 작업`), "실행 중인 세션"},
	{regexp.MustCompile(`새 작업(을 (일시|받)|이 일시| 일시)`), "새 실행"},
	{regexp.MustCompile(`워크스페이스`), "작업 경로"},
	{regexp.MustCompile(`워크트리`), "Worktree"},
	{regexp.MustCompile(`Hunk[^A-Za-z]*[가-힣]`), "블록"},
	{regexp.MustCompile(`(^|[^A-Za-z.])(Project|Workspace)[^A-Za-z]*[가-힣]|[가-힣][^A-Za-z]*(Project|Workspace)([^A-Za-z]|$)`), "프로젝트, 작업 경로"},
}

// What the Daemon and the Gateway tell the user goes into the screens next to
// the web's own texts, so one thing has the same name in both.
func TestTextsUseOneNameForOneThing(t *testing.T) {
	read := 0
	for _, folder := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
				return err
			}
			files := gotoken.NewFileSet()
			file, err := parser.ParseFile(files, path, nil, 0)
			if err != nil {
				return err
			}
			read++
			ast.Inspect(file, func(node ast.Node) bool {
				literal, ok := node.(*ast.BasicLit)
				if !ok || literal.Kind != gotoken.STRING {
					return true
				}
				text, err := strconv.Unquote(literal.Value)
				if err != nil {
					t.Fatalf("%s: %v", files.Position(literal.Pos()), err)
				}
				// A folder that is registered: no run.
				text = strings.ReplaceAll(text, "작업 경로", "경로")
				for _, old := range oldWords {
					if old.word.MatchString(text) {
						t.Errorf("%s: %s -> %s", files.Position(literal.Pos()), literal.Value, old.now)
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if read < 100 {
		t.Fatalf("only %d files were read", read)
	}
}
