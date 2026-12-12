package harness

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// WorktreePath 把 worktree 放在仓库外，避免出现在仓库自己的 git status 里。
func WorktreePath(t CodingTask) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".agent-lab", "worktrees", filepath.Base(t.Repo), t.ID), nil
}

func CreateWorktree(ctx context.Context, t CodingTask) (string, error) {
	path, err := WorktreePath(t)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err == nil {
		return path, nil // 重跑时接着用
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if _, err := ShOK(ctx, []string{"git", "fetch", "origin", t.Base}, t.Repo); err != nil {
		return "", err
	}
	if _, err := ShOK(ctx, []string{"git", "worktree", "add", "-b", BranchName(t), path, "origin/" + t.Base}, t.Repo); err != nil {
		return "", err
	}
	// 驾驭器自己的文件不进版本库：写进所有 worktree 共用的 info/exclude
	common, err := ShOK(ctx, []string{"git", "rev-parse", "--git-common-dir"}, path)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(path, common)
	}
	if err := os.MkdirAll(filepath.Join(common, "info"), 0o755); err != nil {
		return "", err
	}
	f, err := os.OpenFile(filepath.Join(common, "info", "exclude"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.WriteString("\n/.harness/\n/.claude/settings.local.json\n"); err != nil {
		return "", err
	}
	return path, nil
}

type CleanupCheck struct {
	OK      bool
	Reasons []string
}

// CheckRemovable 在删除前核对：有未提交改动或未推送的提交就不删，免得丢工作。
func CheckRemovable(ctx context.Context, path string) (CleanupCheck, error) {
	var reasons []string
	status, err := ShOK(ctx, []string{"git", "status", "--porcelain"}, path)
	if err != nil {
		return CleanupCheck{}, err
	}
	if status != "" {
		reasons = append(reasons, "有未提交的改动：\n"+status)
	}
	// 不和 @{u} 比：从 origin/main 建出的分支会默认跟踪 origin/main，推送时没加 -u 就会误报。
	// 只看"有没有本地提交不在任何远端分支上"，推到哪个远端分支都算已推送。
	out, err := ShOK(ctx, []string{"git", "rev-list", "--count", "HEAD", "--not", "--remotes"}, path)
	if err != nil {
		return CleanupCheck{}, err
	}
	if n, _ := strconv.Atoi(strings.TrimSpace(out)); n > 0 {
		reasons = append(reasons, fmt.Sprintf("有 %d 个提交没推送到任何远端分支", n))
	}
	return CleanupCheck{OK: len(reasons) == 0, Reasons: reasons}, nil
}

// RemoveWorktree 调用前必须先过 CheckRemovable。剩下的只有驾驭器自己的被忽略文件（.harness/ 等），
// git 仍会因它们拒绝删除，所以先把 .harness/ 归档到运行记录目录，再强制删除。分支保留，PR 不受影响。
func RemoveWorktree(ctx context.Context, t CodingTask) (string, error) {
	path, err := WorktreePath(t)
	if err != nil {
		return "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	archive := filepath.Join(home, ".agent-lab", "runs", fmt.Sprintf("%s-%d", t.ID, time.Now().UnixMilli()))
	if err := os.CopyFS(archive, os.DirFS(filepath.Join(path, ".harness"))); err != nil {
		return "", fmt.Errorf("归档 .harness 失败，未删除工作目录：%w", err)
	}
	if _, err := ShOK(ctx, []string{"git", "worktree", "remove", "--force", path}, t.Repo); err != nil {
		return "", err
	}
	return archive, nil
}
