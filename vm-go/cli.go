//go:build darwin && arm64

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"local.avm/vm/internal/plan"
	"local.avm/vm/internal/profile"
	"local.avm/vm/internal/share"
	"local.avm/vm/internal/update"
)

// The command line does what the settings window does, through the same code,
// so that someone's AI can set the application up without the window.

const cliUsage = `命令按设置窗口的页面列出。

  avm status                                  所有现状（JSON）

网络设置：avm network ...
  avm network sub list
  avm network sub add <链接>                    第一次添加会自动分好线路并生效
  avm network sub rename <订阅ID> <备注>
  avm network sub update [订阅ID]
  avm network sub remove <订阅ID>
  avm network node list                        列出节点（JSON）
  avm network node show <节点>                  一个节点的完整配置（含密码）
  avm network node add <名字> <文件|->           从单个 sing-box 出站（outbound）JSON 手动添加节点
  avm network node remove <节点>
  avm network route list                       列出规则、目的地和线路
  avm network route set <规则> <跳>...           每个参数是一跳；同一跳里用逗号分开的节点是几选一。
                                              多个参数是按顺序串联。直连写 direct。
  avm network route on|off <规则>               关掉的规则会阻断它的流量
  avm network route test <规则>                 测量这条规则各目的地的延迟
  avm network route trace <网址>                实际访问一次，查看命中的规则和所选线路
  avm network proxy status|check|apply         直接用整份 sing-box 配置（会取代上面的规则）

  例：avm network route set ai "节点A,节点B"      # AI 流量在 A、B 里选快的
  例：avm network route set other 节点A 节点C     # 先经过 A，再经过 C
  节点用 list 里的 id 或名字指定。改动网络立即生效，不用重启子电脑。

Tailscale：avm tailnet ...
  avm tailnet on|off                          启用或暂停 Tailscale 接入
  avm tailnet status                          节点、地址、登录与出口批准状态（JSON）
  avm tailnet login-url                       输出当前登录链接
  avm tailnet exit on|off                     申请或停止提供出口节点
  avm tailnet logout                          退出登录并关闭接入

互联互通：avm link ...
  avm link folder list                         共享文件夹
  avm link folder add|on|off <文件夹路径>
  avm link hostControl on|off                  主电脑 AI 可以操作子电脑
  avm link guestControl on|off                 子电脑 AI 可以操作主电脑

高级设置：avm advanced ...
  avm advanced clipboard|audio|microphone on|off
  avm advanced cpus|memory <数字>               内存单位 GB，下次启动子电脑生效
  avm advanced disk <GB>                       硬盘下次启动子电脑扩大；生效前可改回，之后缩不回去
  avm advanced repair-screen-sharing           关机后登记修复，下次启动时重写屏幕共享授权
  avm advanced update                          安装新版本
  avm advanced delete --yes                    删除子电脑（不删网络和共享设置）

子电脑
  avm create                                   从标准输入读密码并创建子电脑，安装文件存到「下载」
  avm start                                    启动
  avm stop                                     关机`

var ruleNames = map[string]string{"ai": "claude", "claude": "claude", "AI": "claude", "cn": "cn", "中国大陆": "cn", "国内": "cn", "lan": plan.LAN, "本地网络": plan.LAN, "局域网": plan.LAN, "other": "other", "其他": "other", "chatgpt": plan.ChatGPT, "ChatGPT": plan.ChatGPT, "gemini": plan.Gemini, "Gemini": plan.Gemini, "grok": plan.Grok, "Grok": plan.Grok,
	"google": "google", "youtube": "youtube", "apple": "apple", "microsoft": "microsoft", "github": "github", "telegram": "telegram", "x": "twitter", "X": "twitter", "netflix": "netflix", "udp": "udp", "UDP": "udp"}

type cli struct {
	w   *routingWindow
	out io.Writer
}

func runCLI(opts options, args []string, out io.Writer) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	config := opts.proxy
	if config == "" {
		config = filepath.Join(opts.root, "singbox.json")
	}
	c := cli{&routingWindow{root: opts.root, gateway: opts.gateway, config: config, home: home}, out}
	return c.run(args)
}

func (c cli) run(args []string) error {
	if len(args) == 0 {
		return errors.New(cliUsage)
	}
	verb, rest := args[0], args[1:]
	switch verb {
	case "help":
		fmt.Fprintln(c.out, cliUsage)
		return nil
	case "status":
		return c.status()
	case "network":
		return c.network(rest)
	case "tailnet":
		return c.tailnet(rest)
	case "link":
		return c.link(rest)
	case "advanced":
		return c.advanced(rest)
	case "create":
		return c.create(rest)
	case "stop":
		return c.stop()
	}
	return fmt.Errorf("没有 %q 这个命令\n\n%s", verb, cliUsage)
}

func (c cli) network(args []string) error {
	if len(args) > 0 {
		verb, rest := args[0], args[1:]
		var group func([]string) error
		switch verb {
		case "node":
			group = c.node
		case "sub":
			group = c.sub
		case "route":
			group = c.route
		}
		if group != nil {
			if err := c.load(); err != nil {
				return err
			}
			return group(rest)
		}
	}
	return errors.New("用法：avm network sub|node|route|proxy ...，运行 avm help 查看")
}

func (c cli) link(args []string) error {
	if len(args) > 0 && args[0] == "folder" {
		return c.share(args[1:])
	}
	if len(args) == 2 && (args[0] == "hostControl" || args[0] == "guestControl") {
		return c.toggle(args[0], args[1])
	}
	return errors.New("用法：avm link folder list|add|on|off，或 avm link hostControl|guestControl on|off")
}

func (c cli) advanced(args []string) error {
	usage := errors.New("用法：avm advanced clipboard|audio|microphone on|off | cpus|memory <数字> | disk <GB> | repair-screen-sharing | update | delete --yes")
	if len(args) == 0 {
		return usage
	}
	switch name := args[0]; {
	case (name == "clipboard" || name == "audio" || name == "microphone") && len(args) == 2:
		return c.toggle(name, args[1])
	case (name == "cpus" || name == "memory") && len(args) == 2:
		return c.resize(name, args[1])
	case name == "disk" && len(args) == 2:
		return c.resize(name, args[1])
	case name == "repair-screen-sharing" && len(args) == 1:
		return c.repairScreenSharing()
	case name == "update" && len(args) == 1:
		version, err := installUpdate()
		if err != nil {
			return err
		}
		if version == "" {
			fmt.Fprintln(c.out, "已经是最新版本", update.Version())
		} else {
			fmt.Fprintln(c.out, "已更新到", version)
		}
		return nil
	case name == "delete":
		return c.delete(args[1:])
	}
	return usage
}

func (c cli) repairScreenSharing() error {
	root := c.w.root
	// 共享锁阻止启动读走标记，也让 avm stop 仍能识别子电脑已关机。
	lock, err := os.OpenFile(filepath.Join(root, "guest.lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return errors.New("请先关闭子电脑，再登记屏幕共享授权修复")
		}
		return fmt.Errorf("获取子电脑磁盘锁：%w", err)
	}
	bundle := filepath.Join(root, "Guest.vm")
	info, err := os.Lstat(bundle)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("还没有子电脑")
	case err != nil:
		return err
	case !info.IsDir():
		return errors.New("子电脑目录无效")
	}
	marker := filepath.Join(bundle, grantMarker)
	// 首次配置的标记已包含屏幕共享授权，也负责首次登录后的自动重启。
	if state, err := os.ReadFile(marker); err == nil {
		switch string(state) {
		case "", grantRestarted, grantScreenRepair:
		default:
			return errors.New("待授权标记内容无法识别")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else {
		// 并发登记也只会发布完整的修复标记。
		file, err := os.CreateTemp(bundle, ".grant-pending-")
		if err != nil {
			return err
		}
		defer os.Remove(file.Name())
		_, err = file.WriteString(grantScreenRepair)
		if err := errors.Join(err, file.Close()); err != nil {
			return err
		}
		if err := os.Rename(file.Name(), marker); err != nil {
			return err
		}
	}
	fmt.Fprintln(c.out, "已登记屏幕共享授权修复。下次启动子电脑时离线写入，结果见 launcher.log 或启动终端。")
	return nil
}

func (c cli) json(value any) error {
	encoder := json.NewEncoder(c.out)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func (c cli) load() error {
	hash, err := savedHash(c.w.config)
	if err != nil {
		return err
	}
	body, err := plan.Load(c.w.config)
	if err != nil {
		return err
	}
	if body.Rules == nil {
		body.Rules = map[string]plan.Rule{}
	}
	c.w.body, c.w.hash, c.w.exits = body, hash, loadExits(c.w.root)
	return nil
}

// save applies the layout. The gateway checks it first and a refused one leaves
// the saved configuration as it was.
func (c cli) save() error {
	data, err := c.w.body.Compile()
	if err != nil {
		return err
	}
	if err := saveProxyIf(c.w.gateway, c.w.config, data, &c.w.hash); err != nil {
		return err
	}
	c.w.hash = profile.Hash(data)
	return nil
}

func (c cli) nodeName(id string) string {
	if id == plan.Direct {
		return "直连"
	}
	for _, n := range c.w.body.Nodes {
		if n.ID == id {
			return n.Name
		}
	}
	return id
}

// find resolves what the user typed to one node: its ID, its name, or a part
// of the name that no other node shares.
func (c cli) find(typed string) (string, error) {
	if typed == "direct" || typed == "直连" || typed == plan.Direct {
		return plan.Direct, nil
	}
	var exact, partial []string
	for _, n := range c.w.body.Nodes {
		switch {
		case n.ID == typed:
			return n.ID, nil
		case n.Name == typed:
			exact = append(exact, n.ID)
		case strings.Contains(n.Name, typed):
			partial = append(partial, n.ID)
		}
	}
	if len(exact) == 0 {
		exact = partial
	}
	switch len(exact) {
	case 1:
		return exact[0], nil
	case 0:
		return "", fmt.Errorf("没有叫 %q 的节点，用 avm network node list 查看", typed)
	}
	return "", fmt.Errorf("有 %d 个节点匹配 %q，请改用 id：%s", len(exact), typed, strings.Join(exact, " "))
}

func (c cli) node(args []string) error {
	switch {
	case len(args) == 1 && args[0] == "list":
		list := []map[string]any{}
		for _, n := range c.w.body.Nodes {
			item := map[string]any{"id": n.ID, "name": n.Name, "type": n.Kind, "manual": c.w.body.Own(n)}
			if country := c.w.exits[n.ID]; country != "" {
				item["country"] = country
			}
			if n.Missing {
				item["removed_from_subscription"] = true
			}
			list = append(list, item)
		}
		return c.json(list)
	case len(args) == 2 && args[0] == "show":
		id, err := c.find(args[1])
		if err != nil {
			return err
		}
		for _, n := range c.w.body.Nodes {
			if n.ID == id {
				return c.json(n.Dial)
			}
		}
		return errors.New("直连没有配置")
	case len(args) == 3 && args[0] == "add":
		return c.addNode(args[1], args[2])
	case len(args) == 2 && args[0] == "remove":
		id, err := c.find(args[1])
		if err != nil {
			return err
		}
		for rule, saved := range c.w.body.Rules {
			for _, stage := range saved.Stages {
				if slices.Contains(stage, id) {
					return fmt.Errorf("规则 %s 还在用它，先用 avm network route set 换掉", rule)
				}
			}
		}
		before := len(c.w.body.Nodes)
		c.w.body.Nodes = slices.DeleteFunc(c.w.body.Nodes, func(n plan.Node) bool { return n.ID == id })
		if len(c.w.body.Nodes) == before {
			return errors.New("直连不能删除")
		}
		if err := c.save(); err != nil {
			return err
		}
		fmt.Fprintln(c.out, "已删除")
		return nil
	}
	return errors.New("用法：avm network node list | show <节点> | add <名字> <文件|-> | remove <节点>")
}

func (c cli) addNode(name, source string) error {
	var data []byte
	var err error
	if source == "-" {
		data, err = io.ReadAll(io.LimitReader(os.Stdin, 64<<10))
	} else {
		data, err = os.ReadFile(source)
	}
	if err != nil {
		return err
	}
	var dial map[string]any
	if err := json.Unmarshal(data, &dial); err != nil {
		return fmt.Errorf("需要一个 sing-box 出站的 JSON 对象：%w", err)
	}
	kind, _ := dial["type"].(string)
	if kind == "" || kind == "direct" || kind == "block" || kind == "selector" || kind == "urltest" {
		return errors.New(`需要一个具体节点的配置，例如 {"type":"socks","server":"203.0.113.1","server_port":1080}`)
	}
	delete(dial, "tag")
	delete(dial, "detour")
	if err := resolveServer(dial); err != nil {
		return err
	}
	// A source of its own keeps a subscription from adopting it by name.
	node := plan.Node{ID: fmt.Sprintf("manual-%d", time.Now().UnixNano()), Name: name, Kind: kind, Dial: dial, Source: plan.ManualSource}
	// The gateway only checks what a route uses, so try it on its own first.
	trial, err := plan.Plan{Nodes: []plan.Node{node}, Rules: map[string]plan.Rule{"other": {Stages: [][]string{{node.ID}}}}}.Compile()
	if err != nil {
		return err
	}
	scratch, err := os.MkdirTemp(c.w.root, ".node-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	if err := saveProxyIf(c.w.gateway, filepath.Join(scratch, "singbox.json"), trial, nil); err != nil {
		return fmt.Errorf("网关不接受这个节点：%w", err)
	}
	c.w.body.Nodes = append(c.w.body.Nodes, node)
	if err := c.save(); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "已添加，id：%s\n用 avm network route set 让某条规则走它，再用 avm network route test 验证。\n", node.ID)
	return nil
}

// resolveServer does for a typed node what is done for a subscribed one: the
// gateway only dials addresses, and TLS still needs the name.
func resolveServer(dial map[string]any) error {
	host, _ := dial["server"].(string)
	if host == "" {
		return nil
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return nil
	}
	address, err := plan.Resolve(context.Background(), host)
	if err != nil {
		return fmt.Errorf("解析不了服务器地址 %s：%w", host, err)
	}
	dial["server"] = address
	if tls, ok := dial["tls"].(map[string]any); ok {
		if name, _ := tls["server_name"].(string); name == "" {
			tls["server_name"] = host
		}
	}
	return nil
}

func (c cli) sub(args []string) error {
	request := map[string]any{}
	switch {
	case len(args) == 1 && args[0] == "list":
		return c.json(c.w.body.Listed())
	case len(args) == 2 && args[0] == "add":
		request["link"] = args[1]
	case len(args) == 3 && args[0] == "rename":
		request["id"], request["name"], request["rename"] = args[1], args[2], true
	case len(args) >= 1 && len(args) <= 2 && args[0] == "update":
		if len(c.w.body.Subscriptions) == 0 {
			return errors.New("还没有订阅")
		}
		if len(args) == 2 {
			request["id"] = args[1]
		}
	case len(args) == 2 && args[0] == "remove":
		if c.w.body.Link(args[1]) == "" {
			return errors.New("没有这个订阅，用 avm network sub list 查看 id")
		}
		request["id"], request["remove"] = args[1], true
	default:
		return errors.New("用法：avm network sub list | add <链接> | rename <id> <备注> | update [id] | remove <id>")
	}
	input, err := json.Marshal(request)
	if err != nil {
		return err
	}
	// The window's own handling, with its messages printed instead of shown.
	message := ""
	listen(func(payload map[string]any) {
		if text, _ := payload["message"].(string); text != "" {
			message = text
		}
	})
	defer listen(nil)
	c.w.subscribe(string(input))
	if strings.Contains(message, "没有保存：") || strings.HasPrefix(message, "没有删除：") || strings.HasPrefix(message, "没有改名：") {
		return errors.New(message)
	}
	if message == "" {
		message = "没有变化"
	}
	fmt.Fprintln(c.out, message)
	return nil
}

func (c cli) route(args []string) error {
	if len(args) == 1 && args[0] == "list" {
		known := map[string]plan.Node{}
		for _, n := range c.w.body.Nodes {
			known[n.ID] = n
		}
		list := []map[string]any{}
		groups, err := c.w.body.Layout()
		if err != nil {
			return err
		}
		for _, group := range groups {
			rule := group.Rule
			if group.Lead == plan.LAN && !group.Saved {
				rule = plan.Rule{Stages: [][]string{{plan.Direct}}}
			}
			hops := [][]string{}
			for _, stage := range rule.Hops(known) {
				names := []string{}
				for _, id := range stage {
					names = append(names, c.nodeName(id))
				}
				hops = append(hops, names)
			}
			id := group.Lead
			if id == "claude" {
				id = "ai"
			}
			list = append(list, map[string]any{"rule": id, "name": plan.GroupName(group.Modules), "destinations": group.Modules, "on": !rule.Disabled, "hops": hops})
		}
		return c.json(list)
	}
	if len(args) == 2 && args[0] == "trace" {
		return c.trace(args[1])
	}
	if len(args) < 2 || ruleNames[args[1]] == "" || (args[0] == "set" && len(args) < 3) || (args[0] != "set" && len(args) != 2) {
		return errors.New("用法：avm network route list | set <ai|chatgpt|gemini|grok|cn|lan|google|youtube|apple|microsoft|github|telegram|x|netflix|udp|other> <跳>... | on|off|test <规则> | trace <网址>")
	}
	// A destination is routed by its group's rule.
	id := c.w.body.LeadOf(ruleNames[args[1]])
	rule, saved := c.w.body.Rules[id]
	// One still in the library has no route to switch or measure; set places it.
	if args[0] != "set" {
		if groups, err := c.w.body.Layout(); err == nil && !slices.ContainsFunc(groups, func(g plan.Group) bool { return slices.Contains(g.Modules, id) }) {
			return errors.New("这个目的地还在目标库，会按图上已有规则匹配。用 route set 给它单独配置线路")
		}
	}
	if id == plan.LAN && !saved {
		rule = plan.Rule{Stages: [][]string{{plan.Direct}}}
	}
	switch args[0] {
	case "set":
		var stages [][]string
		for _, hop := range args[2:] {
			var stage []string
			for _, typed := range strings.Split(hop, ",") {
				node, err := c.find(strings.TrimSpace(typed))
				if err != nil {
					return err
				}
				stage = append(stage, node)
			}
			stages = append(stages, stage)
		}
		rule.Stages, rule.Mode, rule.Selected, rule.Chains = stages, "", 0, nil
	case "on", "off":
		rule.Disabled = args[0] == "off"
	case "test":
		if id == plan.LAN {
			return errors.New("本地网络规则没有可以测的网站")
		}
		result, err := c.w.probeDraft(id, c.w.body.Rules)
		if err != nil {
			return err
		}
		return c.json(map[string]any{"sites_ms": result.Sites})
	default:
		return errors.New("用法：avm network route list | set | on | off | test")
	}
	c.w.body.Rules[id] = rule
	if err := c.save(); err != nil {
		return err
	}
	fmt.Fprintln(c.out, "已生效")
	return nil
}

func (c cli) trace(site string) error {
	result, err := c.w.trace(site, c.w.body.Rules)
	if err != nil {
		return err
	}
	rule := result.Rule
	if rule == "claude" {
		rule = "ai"
	}
	nodes := []string{}
	for _, id := range result.Path {
		nodes = append(nodes, c.nodeName(id))
	}
	return c.json(map[string]any{"site": result.Site, "rule": rule, "nodes": nodes, "blocked": result.Blocked, "ok": result.OK, "ms": result.MS})
}

func (c cli) share(args []string) error {
	if len(args) == 1 && args[0] == "list" {
		folders, err := listShares(c.w.root, c.w.home)
		if err != nil {
			return err
		}
		list := []map[string]any{}
		for _, f := range folders {
			list = append(list, map[string]any{"path": f.Path, "on": f.On, "guest_path": f.Guest})
		}
		return c.json(list)
	}
	if len(args) != 2 {
		return errors.New("用法：avm link folder list | add|on|off <文件夹路径>")
	}
	path, err := filepath.Abs(args[1])
	if err != nil {
		return err
	}
	switch args[0] {
	case "add":
		err = addShare(c.w.root, c.w.home, path)
	case "on", "off":
		err = changeShares(c.w.root, c.w.home, func(folders []share.Folder) ([]share.Folder, error) {
			i := slices.IndexFunc(folders, func(f share.Folder) bool { return f.Path == path })
			if i < 0 {
				return nil, errors.New("列表里没有这个文件夹，先用 avm link folder add")
			}
			folders[i].On = args[0] == "on"
			return folders, nil
		})
	default:
		return errors.New("用法：avm link folder list | add|on|off <文件夹路径>")
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(c.out, "已生效")
	return nil
}

// switches names the preferences the command line can turn on and off.
func switches(p *preferences) map[string]*bool {
	return map[string]*bool{"clipboard": &p.Clipboard, "audio": &p.Audio, "microphone": &p.Microphone, "hostControl": &p.HostControl, "guestControl": &p.GuestControl}
}

func (c cli) toggle(name, value string) error {
	p := loadPreferences(c.w.root)
	target := switches(&p)[name]
	if target == nil || (value != "on" && value != "off") {
		return errors.New("开关只能是 on 或 off")
	}
	*target = value == "on"
	if err := savePreferences(c.w.root, p); err != nil {
		return err
	}
	switch {
	case name == "audio" || name == "microphone":
		fmt.Fprintln(c.out, "下次启动子电脑生效")
	case name == "guestControl" && *target:
		fmt.Fprintln(c.out, "已打开。子电脑里的程序现在能完全控制主电脑。")
	default:
		fmt.Fprintln(c.out, "已生效")
	}
	return nil
}

func (c cli) resize(name, typed string) error {
	value, err := strconv.Atoi(typed)
	if err != nil {
		return errors.New("请给一个数字")
	}
	state, err := readSettingsState(c.w.root, c.w.home)
	if err != nil {
		return err
	}
	if !state.Guest {
		return errors.New("还没有子电脑")
	}
	bundle := filepath.Join(c.w.root, "Guest.vm")
	switch name {
	case "disk":
		err = setDiskTarget(bundle, value)
	case "cpus":
		err = setResources(bundle, value, state.Memory)
	case "memory":
		err = setResources(bundle, state.CPUs, value)
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(c.out, "下次启动子电脑生效")
	return nil
}

func (c cli) status() error {
	if err := c.load(); err != nil {
		return err
	}
	state, err := readSettingsState(c.w.root, c.w.home)
	if err != nil {
		return err
	}
	network := map[string]any{"state": "not running", "nodes": len(c.w.body.Nodes), "subscriptions": len(c.w.body.Subscriptions)}
	running := guestPID(c.w.root) != 0
	if running {
		if gateway, err := profile.ReadStatus(filepath.Dir(c.w.config)); err == nil {
			network["state"], network["config_applied"], network["reason"] = gateway.State, configMatches(c.w.config, gateway.AppliedHash), gateway.Reason
		}
	}
	shared := []string{}
	for _, f := range state.Folders {
		if f.On {
			shared = append(shared, f.Path)
		}
	}
	p := loadPreferences(c.w.root)
	tailnet, _ := profile.ReadTailnet(c.w.root, running)
	return c.json(map[string]any{
		"version": update.Version(), "profile": c.w.root, "tailnet": tailnet,
		"vm":       map[string]any{"exists": state.Guest, "running": running},
		"network":  network,
		"link":     map[string]any{"folders": shared, "hostControl": p.HostControl, "guestControl": p.GuestControl},
		"advanced": map[string]any{"clipboard": p.Clipboard, "audio": p.Audio, "microphone": p.Microphone, "cpus": state.CPUs, "memory_gb": state.Memory, "disk_gb": state.Disk, "disk_target_gb": state.DiskTarget, "disk_grow_error": state.DiskGrowError},
	})
}

// guestPID is the running VM process, found through the lock it holds, or 0.
func guestPID(root string) int {
	lock, err := os.OpenFile(filepath.Join(root, "guest.lock"), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return 0
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) == nil {
		return 0
	}
	data, err := io.ReadAll(io.LimitReader(lock, 32))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 1 {
		// Held by a version that did not write its number.
		return -1
	}
	return pid
}

func (c cli) stop() error {
	pid := guestPID(c.w.root)
	switch {
	case pid == 0:
		fmt.Fprintln(c.out, "子电脑没有开着")
		return nil
	case pid < 0:
		return errors.New("请在子电脑窗口里关机")
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return err
	}
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(time.Second) {
		if guestPID(c.w.root) == 0 {
			fmt.Fprintln(c.out, "已关机")
			return nil
		}
	}
	return errors.New("子电脑还没关掉")
}

func (c cli) delete(args []string) error {
	if len(args) != 1 || args[0] != "--yes" {
		return errors.New("删除后子电脑里的东西全部没有了。确定的话运行：avm advanced delete --yes")
	}
	if guestPID(c.w.root) != 0 {
		return errors.New("子电脑开着，先运行 avm stop")
	}
	if err := os.WriteFile(filepath.Join(c.w.root, deleteMarker), nil, 0600); err != nil {
		return err
	}
	if err := removeDeletedGuest(c.w.root); err != nil {
		return err
	}
	fmt.Fprintln(c.out, "已删除")
	return nil
}

func (c cli) create(args []string) error {
	if _, err := os.Stat(filepath.Join(c.w.root, "Guest.vm")); err == nil {
		return errors.New("已经有子电脑了")
	}
	if len(args) != 0 {
		return errors.New("用法：avm create")
	}
	password, err := promptPassword("子电脑密码")
	if err != nil {
		return err
	}
	last := ""
	var final setupState
	listen(func(payload map[string]any) {
		state, ok := payload["setup"].(setupState)
		if !ok {
			return
		}
		final = state
		line := ""
		switch state.Step {
		case "downloading":
			if state.Total > 0 {
				line = fmt.Sprintf("下载 macOS %d%%", state.Received*100/state.Total)
			}
		case "installing":
			line = fmt.Sprintf("安装 %d%%", state.Percent)
		}
		if line != "" && line != last {
			last = line
			fmt.Fprintln(c.out, line)
		}
	})
	defer listen(nil)
	if done := c.w.create(password); done != nil {
		<-done
	}
	switch final.Step {
	case "done":
		fmt.Fprintln(c.out, "创建好了。运行 avm start 打开，第一次开机会自己完成设置。")
		return nil
	case "space":
		return noSpace{final}
	}
	return fmt.Errorf("没有创建成功：%s", c.w.creation.problem)
}

func promptPassword(label string) (password string, err error) {
	fd := int(os.Stdin.Fd())
	mode, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if errors.Is(err, unix.ENOTTY) {
		return readPassword(os.Stdin)
	}
	if err != nil {
		return "", err
	}
	// Interrupting a password prompt must restore the terminal's echo.
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGTSTP)
	defer signal.Stop(interrupted)
	hidden := *mode
	hidden.Lflag &^= unix.ECHO | unix.ECHONL
	if err := unix.IoctlSetTermios(fd, unix.TIOCSETA, &hidden); err != nil {
		return "", err
	}
	defer func() {
		err = errors.Join(err, unix.IoctlSetTermios(fd, unix.TIOCSETAF, mode))
		fmt.Fprintln(os.Stderr)
	}()
	fmt.Fprintf(os.Stderr, "%s（至少 4 位）：", label)
	type result struct {
		password string
		err      error
	}
	done := make(chan result, 1)
	go func() {
		password, err := readPassword(os.Stdin)
		done <- result{password, err}
	}()
	select {
	case read := <-done:
		return read.password, read.err
	case <-interrupted:
		return "", errors.New("已取消输入密码")
	}
}
