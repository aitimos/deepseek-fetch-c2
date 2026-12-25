// tsctl: teamserver 操作端 CLI
//
//	python 版本对应物，使用 Go 重写：
//	  tsctl --list
//	  tsctl --session <cid> --exec "id" [--nowait] [--wait 120]
//	  tsctl --session <cid> --tasks
//	  tsctl --session <cid> --results [--task <id>]
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

const defaultBase = "http://127.0.0.1:8899"

type SessionView struct {
	CID         string         `json:"cid"`
	Online      bool           `json:"online"`
	LastSeen    float64        `json:"last_seen"`
	LastSeenAgo float64        `json:"last_seen_ago"`
	FirstSeen   float64        `json:"first_seen"`
	Beacons     int            `json:"beacons"`
	Host        map[string]any `json:"host"`
	Queued      int            `json:"queued"`
	InFlight    int            `json:"in_flight"`
	Done        int            `json:"done"`
}

type TaskItem struct {
	ID           string  `json:"id"`
	Cmd          string  `json:"cmd"`
	Status       string  `json:"status"`
	CreatedAt    float64 `json:"created_at,omitempty"`
	DeliveredAt  float64 `json:"delivered_at,omitempty"`
	DeliveredSeq string  `json:"delivered_seq,omitempty"`
	DoneAt       float64 `json:"done_at,omitempty"`
	Requeues     int     `json:"requeues,omitempty"`
}

type ResultItem struct {
	Ts      float64 `json:"ts"`
	CID     string  `json:"cid"`
	Rid     string  `json:"rid"`
	TaskID  string  `json:"task_id"`
	Seq     string  `json:"seq"`
	Len     int     `json:"len"`
	WireLen int     `json:"wire_len,omitempty"`
	Text    string  `json:"text"`
}

type AddResponse struct {
	OK      bool   `json:"ok"`
	ID      string `json:"id"`
	Session string `json:"session"`
	Error   string `json:"error"`
}

var httpClient = &http.Client{Timeout: 30 * time.Second}

func apiGet(base, path string, params map[string]string) ([]byte, error) {
	u := base + path
	if len(params) > 0 {
		q := url.Values{}
		for k, v := range params {
			if v != "" {
				q.Set(k, v)
			}
		}
		if enc := q.Encode(); enc != "" {
			u += "?" + enc
		}
	}
	resp, err := httpClient.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return b, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(b))
	}
	return b, nil
}

func getJSON(base, path string, params map[string]string, out any) error {
	b, err := apiGet(base, path, params)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func cmdList(base string) int {
	var sessions []SessionView
	if err := getJSON(base, "/op/sessions", nil, &sessions); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(sessions) == 0 {
		fmt.Println("(no sessions)")
		return 0
	}
	fmt.Printf("%-26s %-7s %8s %-16s %-8s %4s %5s %4s\n",
		"CID", "STATUS", "AGO(s)", "HOST", "USER", "INFL", "QUEUE", "DONE")
	for _, s := range sessions {
		status := "offline"
		if s.Online {
			status = "online"
		}
		hostname := str(s.Host["hostname"])
		user := str(s.Host["user"])
		if len(hostname) > 16 {
			hostname = hostname[:16]
		}
		if len(user) > 8 {
			user = user[:8]
		}
		fmt.Printf("%-26s %-7s %8.0f %-16s %-8s %4d %5d %4d\n",
			s.CID, status, s.LastSeenAgo, hostname, user, s.InFlight, s.Queued, s.Done)
		if osinfo := str(s.Host["os"]); osinfo != "" {
			fmt.Printf("%-26s   os=%s arch=%s pid=%s interval=%ss cwd=%s\n",
				"", osinfo, str(s.Host["arch"]), str(s.Host["pid"]),
				str(s.Host["interval"]), str(s.Host["cwd"]))
		}
	}
	return 0
}

func str(v any) string {
	switch x := v.(type) {
	case nil:
		return "-"
	case string:
		return x
	case float64:
		if x == float64(int64(x)) {
			return fmt.Sprintf("%d", int64(x))
		}
		return fmt.Sprintf("%v", x)
	default:
		return fmt.Sprintf("%v", x)
	}
}

func cmdExec(base, session, command string, wait int, nowait bool) int {
	var add AddResponse
	if err := getJSON(base, "/op/add", map[string]string{"i": session, "cmd": command}, &add); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	tid := add.ID
	fmt.Printf("[*] queued task %s for session %s\n", tid, session)
	if nowait {
		return 0
	}
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	printed := map[string]bool{}
	for time.Now().Before(deadline) {
		var tasks []TaskItem
		if err := getJSON(base, "/op/tasks",
			map[string]string{"i": session, "id": tid}, &tasks); err == nil {
			st := "?"
			if len(tasks) > 0 {
				st = tasks[0].Status
			}
			if !printed[st] {
				fmt.Printf("[*] status=%s\n", st)
				printed[st] = true
			}
			if st == "done" {
				var results []ResultItem
				if err := getJSON(base, "/op/results",
					map[string]string{"i": session, "t": tid}, &results); err == nil && len(results) > 0 {
					fmt.Printf("=== 输出 ===\n%s\n", results[len(results)-1].Text)
					return 0
				}
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	fmt.Printf("[!] 等待超时(%ds), 任务 %s 仍在队列/执行中; 之后可用 --results 查看\n", wait, tid)
	return 1
}

func cmdTasks(base, session string) int {
	var tasks []TaskItem
	if err := getJSON(base, "/op/tasks", map[string]string{"i": session}, &tasks); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(tasks) == 0 {
		fmt.Println("(no tasks)")
		return 0
	}
	for _, t := range tasks {
		fmt.Printf("%10s  %-10s  %s\n", t.ID, t.Status, t.Cmd)
		fmt.Printf("%12s created=%s delivered=%s done=%s requeues=%d\n", "",
			fmtUnix(t.CreatedAt), fmtUnix(t.DeliveredAt), fmtUnix(t.DoneAt), t.Requeues)
	}
	return 0
}

func fmtUnix(ts float64) string {
	if ts <= 0 {
		return "-"
	}
	return time.Unix(0, int64(ts*1e9)).Format("15:04:05.000")
}

func cmdResults(base, session, taskID string) int {
	params := map[string]string{"i": session, "t": taskID}
	var results []ResultItem
	if err := getJSON(base, "/op/results", params, &results); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(results) == 0 {
		fmt.Println("(no results)")
		return 0
	}
	for _, r := range results {
		task := r.TaskID
		if task == "" {
			task = "-"
		}
		fmt.Printf("--- ts=%.3f task=%s len=%d\n%s\n", r.Ts, task, r.Len, r.Text)
	}
	return 0
}

func main() {
	var (
		base    = flag.String("base", defaultBase, "teamserver 地址")
		list    = flag.Bool("list", false, "列出 session")
		session = flag.String("session", "", "目标 session cid")
		execCmd = flag.String("exec", "", "投递并执行命令")
		nowait  = flag.Bool("nowait", false, "投递后立即返回")
		wait    = flag.Int("wait", 120, "等待结果秒数")
		tasks   = flag.Bool("tasks", false, "查看任务")
		results = flag.Bool("results", false, "查看回传结果")
		taskID  = flag.String("task", "", "配合 --results 指定任务 id")
	)
	flag.Parse()
	code := 0
	switch {
	case *list:
		code = cmdList(*base)
	case *session == "":
		fmt.Fprintln(os.Stderr, "需要 --list 或 --session <cid>")
		code = 2
	case *execCmd != "":
		code = cmdExec(*base, *session, *execCmd, *wait, *nowait)
	case *tasks:
		code = cmdTasks(*base, *session)
	case *results:
		code = cmdResults(*base, *session, *taskID)
	default:
		flag.Usage()
		code = 2
	}
	os.Exit(code)
}
