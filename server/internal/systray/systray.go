//go:build windows

package systray

import (
	"context"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/getlantern/systray"
	"golang.org/x/sys/windows"

	"github.com/localmediahub/server/internal/web"
)

type Tray struct {
	srvURL string
	onQuit func()
}

func New(srvURL string, onQuit func()) *Tray {
	return &Tray{srvURL: srvURL, onQuit: onQuit}
}

// Run blocks until the user quits the tray.
func (t *Tray) Run() {
	systray.Run(t.onReady, t.onQuit)
}

func (t *Tray) onReady() {
	systray.SetIcon(windowsIcon(web.FaviconPNG))
	status := systray.AddMenuItem("LocalMediaHub · 运行中", "")
	status.Disable()
	address := systray.AddMenuItem(t.srvURL, "服务地址")
	address.Disable()
	systray.AddSeparator()
	open := systray.AddMenuItem("打开管理页", "使用默认浏览器打开 LocalMediaHub")
	copyURL := systray.AddMenuItem("复制服务地址", "复制地址到剪贴板")
	systray.AddSeparator()
	quit := systray.AddMenuItem("退出服务", "停止 LocalMediaHub")

	update := func(message string) {
		status.SetTitle("LocalMediaHub · " + message)
		systray.SetTooltip("LocalMediaHub · " + message + "\n" + t.srvURL)
	}
	update("运行中")
	go func() {
		for {
			select {
			case <-open.ClickedCh:
				if err := openManagementPage(t.srvURL); err != nil {
					slog.Warn("Failed to open management page", "error", err)
					update("打开失败，请复制地址")
				} else {
					update("运行中")
				}
			case <-copyURL.ClickedCh:
				if err := copyAddress(t.srvURL); err != nil {
					slog.Warn("Failed to copy server address", "error", err)
					update("复制失败，请重试")
				} else {
					update("地址已复制")
				}
			case <-quit.ClickedCh:
				systray.Quit()
				return
			}
		}
	}()
}

func openManagementPage(address string) error {
	url, err := windows.UTF16PtrFromString(address)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, nil, url, nil, nil, windows.SW_SHOWNORMAL)
}

func copyAddress(address string) error {
	systemDir, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(systemDir, "clip.exe"))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Stdin = strings.NewReader(address)
	return cmd.Run()
}
