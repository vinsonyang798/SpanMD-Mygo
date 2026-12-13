package fs

import (
	"os"
	"path"
	"path/filepath"
	"strings"
)

type gitignoreRule struct {
	negate            bool
	dirOnly           bool
	anchored          bool
	hasSlash          bool
	pattern           string
	gitignoreDirSlash string
}

type gitignoreMatcher struct {
	rules                 []gitignoreRule
	walkRootFromRepoSlash string
}

func isHardPrunedDir(name string) bool {
	return name == ".git" || name == "node_modules" || name == "target"
}

func isHiddenName(name string) bool {
	return strings.HasPrefix(name, ".")
}

func trimUnescapedTrailingSpaces(line string) string {
	for len(line) > 0 && line[len(line)-1] == ' ' {
		backslashes := 0
		for i := len(line) - 2; i >= 0 && line[i] == '\\'; i-- {
			backslashes++
		}
		if backslashes%2 == 1 {
			break
		}
		line = line[:len(line)-1]
	}
	return line
}

func loadGitignoreFile(dirAbs, gitignoreDirSlash string) []gitignoreRule {
	raw, err := os.ReadFile(filepath.Join(dirAbs, ".gitignore"))
	if err != nil {
		return nil
	}
	lines := strings.Split(string(raw), "\n")
	rules := make([]gitignoreRule, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = trimUnescapedTrailingSpaces(line)
		if line == "" {
			continue
		}
		var r gitignoreRule
		r.gitignoreDirSlash = gitignoreDirSlash
		if strings.HasPrefix(line, "!") {
			r.negate = true
			line = line[1:]
		} else if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
			line = line[1:]
		}
		if line == "" {
			continue
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimRight(line, "/")
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "/") {
			r.anchored = true
			line = strings.TrimPrefix(line, "/")
		}
		if strings.ContainsRune(line, '/') {
			r.hasSlash = true
		}
		r.pattern = line
		rules = append(rules, r)
	}
	return rules
}

func newGitignoreMatcherForRoot(normRoot string) *gitignoreMatcher {
	repoRoot, ok := FindRepoRoot(normRoot)
	if !ok {
		return (&gitignoreMatcher{}).cloneWithDir(normRoot, "")
	}
	relFromRepo, err := filepath.Rel(repoRoot, normRoot)
	if err != nil || relFromRepo == "" || relFromRepo == "." || relFromRepo == ".." || strings.HasPrefix(relFromRepo, ".."+string(filepath.Separator)) {
		return (&gitignoreMatcher{}).cloneWithDir(normRoot, "")
	}

	m := (&gitignoreMatcher{}).cloneWithDir(repoRoot, "")
	curDir := repoRoot
	curRel := ""
	relSlash := filepath.ToSlash(relFromRepo)
	for _, seg := range strings.Split(relSlash, "/") {
		if seg == "" || seg == "." {
			continue
		}
		curDir = filepath.Join(curDir, seg)
		if curRel == "" {
			curRel = seg
		} else {
			curRel += "/" + seg
		}
		m = m.cloneWithDir(curDir, curRel)
	}
	return &gitignoreMatcher{
		rules:                 m.rules,
		walkRootFromRepoSlash: relSlash,
	}
}

func (m *gitignoreMatcher) cloneWithDir(dirAbs, dirSlash string) *gitignoreMatcher {
	effectiveBase := dirSlash
	if m.walkRootFromRepoSlash != "" {
		if dirSlash != "" {
			effectiveBase = m.walkRootFromRepoSlash + "/" + dirSlash
		} else {
			effectiveBase = m.walkRootFromRepoSlash
		}
	}
	extra := loadGitignoreFile(dirAbs, effectiveBase)
	if len(extra) == 0 {
		return m
	}
	nextRules := make([]gitignoreRule, 0, len(m.rules)+len(extra))
	nextRules = append(nextRules, m.rules...)
	nextRules = append(nextRules, extra...)
	return &gitignoreMatcher{
		rules:                 nextRules,
		walkRootFromRepoSlash: m.walkRootFromRepoSlash,
	}
}

func (m *gitignoreMatcher) isIgnored(walkRel, name string, isDir bool) bool {
	if isHiddenName(name) {
		return true
	}
	if isDir && isHardPrunedDir(name) {
		return true
	}
	relSlash := walkRel
	if m.walkRootFromRepoSlash != "" {
		if walkRel != "" {
			relSlash = m.walkRootFromRepoSlash + "/" + walkRel
		} else {
			relSlash = m.walkRootFromRepoSlash
		}
	}
	ignored := false
	for _, r := range m.rules {
		if r.dirOnly && !isDir {
			continue
		}
		subRel := relSlash
		if r.gitignoreDirSlash != "" {
			prefix := r.gitignoreDirSlash + "/"
			if !strings.HasPrefix(relSlash, prefix) {
				continue
			}
			subRel = relSlash[len(prefix):]
		}
		if matchGitignoreRule(r, subRel, name) {
			ignored = !r.negate
		}
	}
	return ignored
}

func matchGitignoreRule(r gitignoreRule, subRel, name string) bool {
	if !r.anchored && !r.hasSlash {
		return matchGlob(r.pattern, name)
	}
	return matchGlob(r.pattern, subRel)
}

func matchGlob(pattern, target string) bool {
	if !strings.Contains(pattern, "**") {
		ok, err := path.Match(pattern, target)
		return err == nil && ok
	}
	patSegs := strings.Split(pattern, "/")
	tgtSegs := strings.Split(target, "/")
	return matchSegments(patSegs, tgtSegs)
}

func matchSegments(pat, tgt []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for len(pat) > 1 && pat[1] == "**" {
				pat = pat[1:]
			}
			if len(pat) == 1 {
				// Trailing "/**" matches descendants inside the directory, not the parent directory itself.
				return len(tgt) > 0
			}
			for i := 0; i <= len(tgt); i++ {
				if matchSegments(pat[1:], tgt[i:]) {
					return true
				}
			}
			return false
		}
		if len(tgt) == 0 {
			return false
		}
		ok, err := path.Match(pat[0], tgt[0])
		if err != nil || !ok {
			return false
		}
		pat = pat[1:]
		tgt = tgt[1:]
	}
	return len(tgt) == 0
}
