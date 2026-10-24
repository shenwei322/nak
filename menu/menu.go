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

// loop draws the menu and dispatches choices until the user quits.
func (c *console) loop() error {
	for {
		doc, err := openProfile(c.options.ConfigPath)
		if err != nil {
			return err
		}

		c.draw(doc)
		choice, err := c.prompt("请选择")
		if err != nil {
			// End of input is how a pipe or a closed terminal ends the session, so
			// treat it as a normal quit instead of an error.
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
			c.status = "已备份并保存 " + c.options.ConfigPath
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
	fmt.Fprintln(c.out, "  5  保存（自动备份为 .bak）")
	fmt.Fprintln(c.out, "  0  退出")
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

	current := listeners[index-1]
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
	for _, entry := range listeners {
		if entry.Port == port && entry.Name != current.Name {
			c.status = fmt.Sprintf("端口 %d 已被 %s 占用", port, entry.Proxy)
			return
		}
	}

	if err := doc.setListenerPort(index-1, port); err != nil {
		c.status = err.Error()
		return
	}
	if err := doc.save(); err != nil {
		c.status = err.Error()
		return
	}
	c.status = fmt.Sprintf("%s 端口已改为 %d，原文件备份为 .bak", current.Proxy, port)
}

// editController changes the controller bind address.
func (c *console) editController(doc *profileDoc) {
	current := doc.controller()
	answer, err := c.prompt(fmt.Sprintf("控制接口地址（当前 %q，留空表示禁用）", current))
	if err != nil {
		c.status = "已取消"
		return
	}

	address := strings.TrimSpace(answer)
	if address == "" {
		c.status = "已取消"
		return
	}
	// The kernel refuses a routable write surface without a secret, so warn here
	// rather than letting the daemon fail to start after the edit.
	if !isLoopback(address) && doc.secret() == "" {
		c.status = "警告：公网地址需要先设置写入密钥，否则内核会拒绝启动"
	}

	doc.setController(address)
	if err := doc.save(); err != nil {
		c.status = err.Error()
		return
	}
	c.status = "控制接口已设为 " + address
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
		c.status = "写入密钥已清除"
		return
	}
	c.status = "写入密钥已更新"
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
