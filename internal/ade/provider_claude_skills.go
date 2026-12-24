package ade

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// A skill or a command is a file with instructions for the model. Its head can
// also let tools run without a question until the end of the turn, or bring
// hooks, and lines of its text can be commands that run as it is loaded. What
// Claude Code asks tells little of that, and about one the user picks it asks
// nothing. So ez-code always asks and shows the beginning of the file. It does
// not try to understand it: whatever it took for harmless would run unasked.

const (
	claudeSkillHead  = 4 << 10
	claudeAgentHead  = 64 << 10
	claudeAgentFiles = 2000
)

// claudeRead is the beginning of a file, and whether there is more of it. A pipe
// at its place must not hold the reader.
func claudeRead(path string, most int64) (text string, more, ok bool) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", false, false
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return "", false, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, most+1))
	return string(raw[:min(int64(len(raw)), most)]), int64(len(raw)) > most, err == nil
}

// configured are the folders that Claude Code takes skills, commands and agents
// from for a session: the user's own, and those of the repository from the
// session's folder up to its root. Those of plugins are not among them.
func (a *claudeAdapter) configured(dir, kind string) []string {
	folders := []string{filepath.Join(a.folder, kind)}
	if !useProjectConfig(a.cfg) {
		return folders
	}
	above := []string{}
	for at := dir; ; at = filepath.Dir(at) {
		above = append(above, filepath.Join(at, ".claude", kind))
		if _, err := os.Lstat(filepath.Join(at, ".git")); err == nil {
			return append(folders, above...)
		}
		if at == filepath.Dir(at) {
			return append(folders, above[0]) // no repository
		}
	}
}

// skillFiles are the files that a skill or a command of this name can have.
// Claude Code itself says which other names it goes by there, one of them that
// of its folder, and whether it is one of its own. Several files can have the
// name, and which of them it takes is not certain.
func (a *claudeAdapter) skillFiles(dir, name string) (files []string, builtin bool) {
	names, foreign := []string{name}, false
	a.mu.Lock()
	for _, v := range a.commands[dir].all {
		command := object(v)
		named := []string{str(command["name"])}
		for _, alias := range rows(command["aliases"]) {
			named = append(named, str(alias))
		}
		if slices.Contains(named, name) {
			names = append(names, named...)
			builtin, foreign = builtin || command["builtin"] == true, foreign || command["builtin"] != true
		}
	}
	a.mu.Unlock()
	skills, commands := a.configured(dir, "skills"), a.configured(dir, "commands")
	for _, name := range names {
		at := filepath.FromSlash(strings.ReplaceAll(name, ":", "/"))
		if !filepath.IsLocal(at) {
			continue
		}
		var places []string
		for _, folder := range skills {
			places = append(places, filepath.Join(folder, at, "SKILL.md"))
		}
		for _, folder := range commands {
			places = append(places, filepath.Join(folder, at+".md"), filepath.Join(folder, at, "SKILL.md"))
		}
		for _, path := range places {
			if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) && !slices.Contains(files, path) {
				files = append(files, path)
			}
		}
	}
	return files, builtin && !foreign && len(files) == 0
}

// skill puts the beginning of these files on a card, as it is.
func (c *claudeCard) skill(files []string) {
	c.add("주의", "스킬과 명령은 불러올 때 명령을 실행하거나, 이번 응답 동안 묻지 않고 쓸 도구(allowed-tools)와 Hook을 정할 수 있습니다. ez-code는 파일의 앞부분을 해석하지 않고 그대로 보여 줍니다.")
	if len(files) == 0 {
		c.add("파일", "찾지 못했습니다. 내용을 확인할 수 없습니다.")
	}
	for _, path := range files {
		c.add("파일", path)
		switch text, more, ok := claudeRead(path, claudeSkillHead); {
		case !ok:
			c.add("내용", "읽지 못했습니다.")
		case more:
			c.add("내용", text)
			c.add("이후 내용", fmt.Sprintf("처음 %d바이트만 표시했습니다. 나머지는 파일에서 확인하세요.", claudeSkillHead))
		default:
			c.add("내용", cmp.Or(text, "(비어 있음)"))
		}
	}
}

// claudeSkillWords is what "always" gives for a skill.
func claudeSkillWords(name string) []any {
	return []any{"이 세션에서 묻지 않음: 스킬 ‘" + claudeRunning(visibleText(name)) + "’ 실행(입력이나 파일 내용이 달라도)"}
}

// Of the file of an agent only its name and its mode are looked for, to tell the
// user of it. Nothing is decided by that.
var (
	claudeAgentName = regexp.MustCompile(`(?m)^name:[ \t]*["']?([^"'\r\n]+?)["']?[ \t\r]*$`)
	claudeAgentMode = regexp.MustCompile(`(?m)^permissionMode:[ \t]*["']?([A-Za-z]+)`)
)

// claudeAbove are the modes that hold for a sub-agent whatever its file says.
var claudeAbove = []string{"acceptEdits", "auto", "bypassPermissions"}

// tellAgentMode shows that a sub-agent works in a mode of its own. Claude Code
// reports it nowhere.
func (a *claudeAdapter) tellAgentMode(c *claudeChat, t *claudeTask, agent string) {
	set := a.agentMode(a.where(c), agent)
	a.mu.Lock()
	defer a.mu.Unlock()
	if set == "" || c.proc == nil {
		return
	}
	now, mode := c.proc.mode(c.proc.launch.mode), claudeModeName(set, "")
	if set == now || slices.Contains(claudeAbove, now) || claudeModeTexts[mode] == "" {
		return
	}
	t.mode = claudeModeTexts[mode]
	a.notice(c, "warning", "보조 에이전트 ‘"+agent+"’은(는) 이 세션과 다른 ‘"+t.mode+"’ 모드로 일합니다. 에이전트 파일에 정해져 있습니다. "+claudeModeEffects[mode])
	a.tell(c, t)
}

// agentMode is the permission mode that the file of an agent sets for it, or
// nothing.
func (a *claudeAdapter) agentMode(dir, agent string) (mode string) {
	left := claudeAgentFiles
	for _, folder := range a.configured(dir, "agents") {
		_ = filepath.WalkDir(folder+"/", func(path string, e fs.DirEntry, err error) error {
			if left--; left < 0 {
				return fs.SkipAll
			}
			if err != nil || e.IsDir() || !strings.HasSuffix(path, ".md") {
				return nil
			}
			text, _, _ := claudeRead(path, claudeAgentHead)
			name, set := claudeAgentName.FindStringSubmatch(text), claudeAgentMode.FindStringSubmatch(text)
			if name != nil && name[1] == agent && set != nil {
				mode = set[1] // the repository's comes last and counts
			}
			return nil
		})
	}
	return mode
}
