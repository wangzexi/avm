// Package plan turns a routing layout (rules made of node hops) into a gateway
// configuration. Traffic that matches no usable route is blocked.
package plan

const Direct = "avm-host-direct"
const Block = "avm-block"

// LAN is the preset for private addresses. Unlike the others it starts out
// routed via the host.
const LAN = "lan"

// HostLAN is the gateway's name for reaching private addresses via the host.
const HostLAN = "host"
const MaxSubscriptionSize = 2 << 20

type Node struct {
	ID   string         `json:"id"`
	Name string         `json:"name"`
	Kind string         `json:"kind"`
	Dial map[string]any `json:"dial,omitempty"`
	// Source identifies the subscription the node came from. Missing marks one
	// that has left it but is kept because a route uses it.
	Source  string `json:"source,omitempty"`
	Missing bool   `json:"missing,omitempty"`
}

// A rule is a sequence of hops, each holding interchangeable nodes. Mode,
// Selected and Chains are the earlier layout, still read and converted.
type Rule struct {
	// Disabled blocks the rule's traffic and keeps its route for later. It
	// never falls through to another rule.
	Disabled bool       `json:"disabled,omitempty"`
	Stages   [][]string `json:"stages,omitempty"`
	Mode     string     `json:"mode,omitempty"`
	Selected int        `json:"selected,omitempty"`
	Chains   [][]string `json:"chains,omitempty"`
}

type Plan struct {
	Nodes []Node          `json:"nodes"`
	Rules map[string]Rule `json:"rules"`
	// Subscriptions are the links to refresh from. They hold access tokens and
	// stay in the private configuration file.
	Subscriptions []string `json:"subscriptions,omitempty"`
	// Names are what the user calls subscriptions, by ID. One without goes by
	// the host of its link.
	Names map[string]string `json:"subscription_names,omitempty"`
}

type Preset struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Suffix []string `json:"suffix,omitempty"`
	Exact  []string `json:"exact,omitempty"`
	// Samples are visited through the rule's route to show whether it works.
	// Each must be a destination the rule actually matches.
	Samples []Sample `json:"samples,omitempty"`
	// Sites and Addresses name rule sets bundled with the gateway.
	Sites     string `json:"-"`
	Addresses string `json:"-"`
}

type Sample struct {
	Name string `json:"name"`
	URL  string `json:"-"`
}

var Presets = []Preset{
	// The ID stays "claude" so saved layouts keep their route.
	{ID: "claude", Name: "AI", Sites: "avm-geosite-ai", Samples: []Sample{{"Claude", "https://claude.ai/"}, {"ChatGPT", "https://chatgpt.com/"}, {"Gemini", "https://gemini.google.com/"}}, Suffix: []string{"anthropic.com", "claude.ai", "claude.com", "claudeusercontent.com", "claudemcpcontent.com", "claudemcpclient.com", "hcaptcha.com"}, Exact: []string{"servd-anthropic-website.b-cdn.net"}},
	{ID: "cn", Name: "中国大陆", Sites: "avm-geosite-cn", Addresses: "avm-geoip-cn", Samples: []Sample{{"百度", "https://www.baidu.com/"}, {"哔哩哔哩", "https://www.bilibili.com/"}, {"淘宝", "https://www.taobao.com/"}}},
	{ID: LAN, Name: "本地网络"},
	{ID: "other", Name: "其他", Samples: []Sample{{"Google", "https://www.google.com/generate_204"}, {"GitHub", "https://github.com/"}, {"YouTube", "https://www.youtube.com/generate_204"}}},
}
