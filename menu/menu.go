// Package menu implements the interactive console reached by running nak with no
// arguments.
//
// The kernel itself is started by systemd as `nak -f sub.yaml`, so that path stays
// untouched: no arguments means a menu, and any argument means serve. A user who
// typed `nak` expecting the daemon would otherwise start a second kernel that
// fails to bind, which is a worse outcome than a menu they can quit.
package menu

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// Options configures the menu.
type Options struct {
	// ConfigPath is the profile being edited.
	ConfigPath string
	// Version is reported in the header.
	Version string
	// In is the input stream, so a test can drive the menu without a terminal.
	In io.Reader
	// Out is where the menu draws.
	Out io.Writer
}

// Run shows the menu until the user quits.
//
// It returns nil when the user quits normally. An error means the profile could
// not be read or written, which the caller reports; a malformed answer is not an
// error, because a typo should re-prompt rather than end the session.
func Run(options Options) error {
	input := options.In
	if input == nil {
		input = os.Stdin
	}
	output := options.Out
	if output == nil {
		output = os.Stdout
	}

	// A menu driven by a pipe would read end-of-file immediately and spin. Saying
	// so plainly is better than printing a menu that cannot be used.
	if file, ok := input.(*os.File); ok {
		if info, err := file.Stat(); err == nil && info.Mode()&os.ModeCharDevice == 0 {
			return fmt.Errorf("nak needs an interactive terminal for the menu; run `nak -f %s` to serve", options.ConfigPath)
		}
	}

	reader := bufio.NewReader(input)
	console := &console{
		reader:  reader,
		out:     output,
		options: options,
	}

	return console.loop()
}

// console holds the menu session state.
type console struct {
	reader  *bufio.Reader
	out     io.Writer
	options Options
	status  string
}

// restartHint is appended after a successful save. Every edit already writes the
// file, but a running kernel read it at startup, so the change takes effect only
// after a restart. Saying nothing would leave a user editing a port, seeing
// success, and wondering why traffic still uses the old one.
const restartHint = "（重启服务生效：systemctl restart nak）"

// loop draws the menu and dispatches choices until the user quits.
//
// The profile is re-read on every redraw so an external change (a subscription
// refresh, or the user's own editor) is picked up. If the file disappears
// mid-session the last good copy keeps the menu usable and the status line says
// what happened, because ending the session over a transient absence would lose
// the user's place for no reason.
func (c *console) loop() error {
	var lastGood *profileDoc

	for {
		doc, err := openProfile(c.options.ConfigPath)
		if err != nil {
			if lastGood == nil {
				return err
			}
			doc = lastGood
			c.status = "配置文件暂时无法读取：" + err.Error()
		} else {
			lastGood = doc
		}

		c.draw(doc)
		choice, err := c.prompt("请选择")
		if err != nil {
			// End of input is how a closed terminal ends the session, so treat it as
			// a normal quit instead of an error.
			fmt.Fprintln(c.out)
			return nil
		}

		switch strings.TrimSpace(choice) {
		case "1":
			c.editListenerPort(doc)
		case "2":
			c.editController(doc)
		case "3":
			c.editSecret(doc)
		case "4":
			c.showDetail(doc)
		case "5":
			c.validate(doc)
		case "0", "q", "Q":
			return nil
		default:
			c.status = "无效选项: " + strings.TrimSpace(choice)
		}
	}
}

// draw prints the header, the current settings, and the actions.
func (c *console) draw(doc *profileDoc) {
	fmt.Fprint(c.out, "\n")
	fmt.Fprintln(c.out, "  nak — Narrow AI Kernel")
	fmt.Fprintln(c.out, "  ─────────────────────────────────────────────")
	fmt.Fprintf(c.out, "  配置文件   %s\n", c.options.ConfigPath)
	fmt.Fprintf(c.out, "  版本       %s\n", c.options.Version)
	fmt.Fprintln(c.out)

	listeners := doc.listeners()
	if len(listeners) == 0 {
		fmt.Fprintln(c.out, "  地区端口   （配置文件中没有 socks 监听）")
	} else {
		fmt.Fprintln(c.out, "  地区端口")
		for index, entry := range listeners {
			fmt.Fprintf(c.out, "    [%d] %-6s %-22s → %d\n",
				index+1, regionLabel(entry.Proxy), entry.Proxy, entry.Port)
		}
	}

	controller := doc.controller()
	if controller == "" {
		controller = "（未设置，控制接口不启动）"
	}
	fmt.Fprintf(c.out, "  控制接口   %s\n", controller)

	secret := doc.secret()
	switch {
	case secret == "":
		fmt.Fprintln(c.out, "  写入密钥   （未设置，仅允许本机绑定）")
	default:
		fmt.Fprintln(c.out, "  写入密钥   已设置")
	}
	fmt.Fprintf(c.out, "  节点数量   %d\n", doc.nodeCount())

	if c.status != "" {
		fmt.Fprintln(c.out)
		fmt.Fprintf(c.out, "  ● %s\n", c.status)
		c.status = ""
	}

	fmt.Fprintln(c.out)
	fmt.Fprintln(c.out, "  ─────────────────────────────────────────────")
	fmt.Fprintln(c.out, "  1  修改地区端口")
	fmt.Fprintln(c.out, "  2  修改控制接口地址")
	fmt.Fprintln(c.out, "  3  设置/清除写入密钥")
	fmt.Fprintln(c.out, "  4  查看全部节点与地区")
	fmt.Fprintln(c.out, "  5  校验配置文件")
	fmt.Fprintln(c.out, "  0  退出")
	fmt.Fprintln(c.out, "  （每次修改立即保存，原文件备份为 .bak）")
	fmt.Fprintln(c.out)
}

// editListenerPort changes one listener's port.
func (c *console) editListenerPort(doc *profileDoc) {
	listeners := doc.listeners()
	if len(listeners) == 0 {
		c.status = "配置文件中没有 socks 监听，无法修改"
		return
	}

	target, err := c.prompt("要修改的地区序号")
	if err != nil {
		c.status = "已取消"
		return
	}
	index, err := strconv.Atoi(strings.TrimSpace(target))
	if err != nil || index < 1 || index > len(listeners) {
		c.status = "序号无效"
		return
	}
	targetIndex := index - 1

	current := listeners[targetIndex]
	answer, err := c.prompt(fmt.Sprintf("新端口（当前 %d）", current.Port))
	if err != nil {
		c.status = "已取消"
		return
	}
	port, err := strconv.Atoi(strings.TrimSpace(answer))
	if err != nil || port < 1 || port > 65535 {
		c.status = "端口必须是 1-65535"
		return
	}
	// Compare by index, not by name: two listeners may share a name, and a
	// name-based check would let the second one claim a port already in use and
	// write a profile that cannot bind.
	for position, entry := range listeners {
		if entry.Port == port && position != targetIndex {
			c.status = fmt.Sprintf("端口 %d 已被 %s 占用", port, entry.Proxy)
			return
		}
	}

	if err := doc.setListenerPort(targetIndex, port); err != nil {
		c.status = err.Error()
		return
	}
	if err := doc.save(); err != nil {
		c.status = err.Error()
		return
	}
	c.status = fmt.Sprintf("%s 端口已改为 %d，原文件备份为 .bak%s", current.Proxy, port, restartHint)
}

// editController changes the controller bind address.
func (c *console) editController(doc *profileDoc) {
	current := doc.controller()
	answer, err := c.prompt(fmt.Sprintf("控制接口地址（当前 %q，输入 - 表示禁用）", current))
	if err != nil {
		c.status = "已取消"
		return
	}

	address := strings.TrimSpace(answer)
	// "-" clears the field. An empty answer is a cancel, which is what a user
	// pressing enter expects; offering "empty means disable" and then treating it
	// as a cancel would be a contradiction in the same prompt.
	if address == "-" {
		doc.setController("")
		if err := doc.save(); err != nil {
			c.status = err.Error()
			return
		}
		c.status = "控制接口已禁用（内核仍会转发流量）" + restartHint
		return
	}

	if err := validateControllerAddress(address); err != nil {
		c.status = err.Error()
		return
	}
	// The kernel refuses a routable write surface without a secret, so say so now
	// rather than letting the daemon fail to start after the edit.
	if !isLoopback(address) && doc.secret() == "" {
		c.status = "警告：公网地址需要先设置写入密钥（选项 3），否则内核会拒绝启动"
		doc.setController(address)
		if err := doc.save(); err != nil {
			c.status = err.Error()
		}
		return
	}

	doc.setController(address)
	if err := doc.save(); err != nil {
		c.status = err.Error()
		return
	}
	c.status = "控制接口已设为 " + address + restartHint
}

// editSecret sets or clears the write secret.
func (c *console) editSecret(doc *profileDoc) {
	answer, err := c.prompt("写入密钥（留空表示清除）")
	if err != nil {
		c.status = "已取消"
		return
	}

	secret := strings.TrimSpace(answer)
	doc.setSecret(secret)
	if err := doc.save(); err != nil {
		c.status = err.Error()
		return
	}
	if secret == "" {
		c.status = "写入密钥已清除" + restartHint
		return
	}
	c.status = "写入密钥已更新" + restartHint
}

// showDetail lists every node and the region it belongs to.
func (c *console) showDetail(doc *profileDoc) {
	nodes := doc.nodeNames()
	if len(nodes) == 0 {
		c.status = "配置文件中没有节点"
		return
	}

	fmt.Fprintln(c.out)
	fmt.Fprintln(c.out, "  节点与地区")
	fmt.Fprintln(c.out, "  ─────────────────────────────────────────────")
	for _, node := range nodes {
		regions := doc.regionsOf(node)
		label := "（未加入任何地区）"
		if len(regions) > 0 {
			label = strings.Join(regions, ", ")
		}
		fmt.Fprintf(c.out, "    %-28s %s\n", node, label)
	}
	fmt.Fprintln(c.out)
	c.status = fmt.Sprintf("共 %d 个节点", len(nodes))
	c.wait()
}

// validate checks the profile against the rules the kernel enforces at startup, so
// a mistake is visible here rather than as a service that will not come up.
func (c *console) validate(doc *profileDoc) {
	problems := make([]string, 0, 4)

	controller := doc.controller()
	if controller != "" {
		if err := validateControllerAddress(controller); err != nil {
			problems = append(problems, "控制接口地址无效："+err.Error())
		}
		if !isLoopback(controller) && doc.secret() == "" {
			problems = append(problems, "控制接口绑定了公网地址但没有写入密钥，内核会拒绝启动")
		}
	}

	listeners := doc.listeners()
	if len(listeners) == 0 {
		problems = append(problems, "没有任何 socks 监听，内核会拒绝启动")
	}
	groups := doc.groupNames()
	seen := make(map[int]string, len(listeners))
	for _, entry := range listeners {
		if entry.Port < 1 || entry.Port > 65535 {
			problems = append(problems, fmt.Sprintf("%s 的端口 %d 无效", entry.Proxy, entry.Port))
			continue
		}
		if owner, exists := seen[entry.Port]; exists {
			problems = append(problems, fmt.Sprintf("端口 %d 被 %s 和 %s 同时占用", entry.Port, owner, entry.Proxy))
			continue
		}
		seen[entry.Port] = entry.Proxy

		// A listener pointing at a group that does not exist is the exact condition
		// the kernel rejects at startup, so reporting it here is what turns the
		// check from a formality into something that saves a restart.
		if entry.Proxy != "" && !contains(groups, entry.Proxy) {
			problems = append(problems, fmt.Sprintf("%s 指向的组 %s 不存在", entry.Name, entry.Proxy))
		}
	}

	// A group whose members are all unknown would load but never carry traffic, so
	// it is worth naming even though the kernel tolerates it.
	for _, group := range groups {
		if !strings.HasPrefix(group, "region-") {
			continue
		}
		if len(doc.regionsOfGroupMembers(group)) == 0 {
			problems = append(problems, fmt.Sprintf("组 %s 没有任何可用节点", group))
		}
	}

	fmt.Fprintln(c.out)
	fmt.Fprintln(c.out, "  配置校验")
	fmt.Fprintln(c.out, "  ─────────────────────────────────────────────")
	if len(problems) == 0 {
		fmt.Fprintln(c.out, "    未发现问题")
		c.status = "校验通过"
	} else {
		for _, problem := range problems {
			fmt.Fprintf(c.out, "    ✗ %s\n", problem)
		}
		c.status = fmt.Sprintf("发现 %d 个问题", len(problems))
	}
	fmt.Fprintln(c.out)
	c.wait()
}

// prompt prints a question and reads one line.
func (c *console) prompt(label string) (string, error) {
	fmt.Fprintf(c.out, "  %s › ", label)
	line, err := c.reader.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// wait pauses so a detail view is readable before the menu redraws.
func (c *console) wait() {
	fmt.Fprint(c.out, "  按回车返回 ")
	_, _ = c.reader.ReadString('\n')
}

// contains reports whether a slice holds a value.
func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// regionLabel turns a group name into the label a user recognises.
func regionLabel(group string) string {
	trimmed, ok := strings.CutPrefix(group, "region-")
	if !ok {
		return group
	}
	// Drop the trailing port segment so the label reads "US" rather than "US-7901".
	if separator := strings.LastIndex(trimmed, "-"); separator > 0 {
		if _, err := strconv.Atoi(trimmed[separator+1:]); err == nil {
			return trimmed[:separator]
		}
	}
	return trimmed
}

// isLoopback reports whether a bind address is reachable only from this host.
func isLoopback(address string) bool {
	host := address
	if separator := strings.LastIndex(address, ":"); separator > 0 {
		host = address[:separator]
	}
	host = strings.Trim(host, "[]")
	switch host {
	case "127.0.0.1", "::1", "localhost":
		return true
	}
	return false
}
