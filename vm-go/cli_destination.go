//go:build darwin && arm64

package main

import (
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"local.avm/vm/internal/plan"
)

func (c cli) destination(args []string) error {
	usage := errors.New("用法：avm network destination list | add <名称> [--suffix 域名] [--domain 域名] [--cidr IP段] | remove <名称|ID>，可加 --json")
	asJSON := slices.Contains(args, "--json")
	args = slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "--json" })
	switch {
	case len(args) == 1 && args[0] == "list":
		destinations := c.w.body.Destinations
		if asJSON {
			return c.json(append([]plan.Destination{}, destinations...))
		}
		if len(destinations) == 0 {
			_, err := fmt.Fprintln(c.out, "还没有自定义目的地")
			return err
		}
		for _, d := range destinations {
			if _, err := fmt.Fprintln(c.out, d.ID, d.Name); err != nil {
				return err
			}
		}
		return nil

	case len(args) >= 2 && args[0] == "add":
		d := plan.Destination{ID: "custom-" + strings.ToLower(rand.Text()), Name: args[1]}
		flags := flag.NewFlagSet("destination add", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		for name, values := range map[string]*[]string{"suffix": &d.Suffix, "domain": &d.Domain, "cidr": &d.CIDR} {
			flags.Func(name, "", func(value string) error {
				*values = append(*values, value)
				return nil
			})
		}
		if err := flags.Parse(args[2:]); err != nil || flags.NArg() != 0 {
			return usage
		}
		d, err := c.w.body.AddDestination(d)
		if err != nil {
			return err
		}
		if err := c.save(); err != nil {
			return err
		}
		if asJSON {
			return c.json(d)
		}
		_, err = fmt.Fprintf(c.out, "已添加 %s（%s），可在线路页的「目标」栏找到。\n", d.Name, d.ID)
		return err

	case len(args) == 2 && args[0] == "remove":
		i := slices.IndexFunc(c.w.body.Destinations, func(d plan.Destination) bool {
			return args[1] == d.ID || strings.EqualFold(args[1], d.Name)
		})
		if i < 0 {
			return fmt.Errorf("没有叫 %q 的自定义目的地，用 avm network destination list 查看", args[1])
		}
		d := c.w.body.Destinations[i]
		hadRoute, err := c.w.body.RemoveDestination(d.ID)
		if err != nil {
			return err
		}
		if err := c.save(); err != nil {
			return err
		}
		message := fmt.Sprintf("已删除 %s（%s）", d.Name, d.ID)
		if hadRoute {
			message += "。已移除它在线路图上的配置，该行其余目的地的线路保留"
		}
		if asJSON {
			return c.json(map[string]any{"id": d.ID, "name": d.Name, "had_route": hadRoute, "message": message})
		}
		_, err = fmt.Fprintln(c.out, message)
		return err
	default:
		return usage
	}
}
