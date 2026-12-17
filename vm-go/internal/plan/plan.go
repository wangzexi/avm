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

// ChatGPT, Gemini and Grok are split off the AI rule on request.
const (
	ChatGPT = "chatgpt"
	Gemini  = "gemini"
	Grok    = "grok"
)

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
	// Members are the other destinations that share this route, and Row is
	// where the group stands on the page. The rule belongs to the group's first
	// destination, its key in Plan.Rules.
	Members []string `json:"members,omitempty"`
	Row     int      `json:"row,omitempty"`
	// Off lists the built-in destinations the user took off the page. Only the
	// rule of 其他 carries it, which is where their traffic goes.
	Off []string `json:"off,omitempty"`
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

// A Preset is a kind of destination. Destinations are grouped by the user; a
// group shares one route and is what the page shows as a row.
type Preset struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Suffix []string `json:"suffix,omitempty"`
	Exact  []string `json:"exact,omitempty"`
	// Samples are visited through the route to show whether it works. Each
	// must be a destination the preset actually matches.
	Samples []Sample `json:"samples,omitempty"`
	// Sites and Addresses name rule sets bundled with the gateway.
	Sites     string `json:"-"`
	Addresses string `json:"-"`
	// Follows names the preset whose group this one joins until the user
	// places it elsewhere.
	Follows string `json:"follows,omitempty"`
	// Extra presets wait in the page's library until the user drags them in;
	// until then their traffic goes with 其他.
	Extra bool `json:"extra,omitempty"`
	// Network limits the match to one transport. Such a preset is written after
	// all the site lists, whatever row it sits in: it takes what they left, so
	// a site's QUIC keeps following its site.
	Network string `json:"-"`
	// After lists presets that must be matched first: this one's list also
	// holds their sites.
	After []string `json:"-"`
}

type Sample struct {
	Name string `json:"name"`
	URL  string `json:"-"`
}

var Presets = []Preset{
	// The ID stays "claude" so saved layouts keep their route: until the user
	// groups them differently, it carries every AI preset.
	{ID: "claude", Name: "Claude", Sites: "avm-geosite-anthropic", Samples: []Sample{{"Claude", "https://claude.ai/"}}, Suffix: []string{"hcaptcha.com"}, Exact: []string{"servd-anthropic-website.b-cdn.net"}},
	{ID: ChatGPT, Name: "ChatGPT", Follows: "claude", Sites: "avm-geosite-openai", Samples: []Sample{{"ChatGPT", "https://chatgpt.com/"}}},
	{ID: Gemini, Name: "Gemini", Follows: "claude", Sites: "avm-geosite-gemini", Samples: []Sample{{"Gemini", "https://gemini.google.com/"}}},
	{ID: Grok, Name: "Grok", Extra: true, Sites: "avm-geosite-xai", Samples: []Sample{{"Grok", "https://grok.com/"}}},
	{ID: "cn", Name: "中国大陆", Sites: "avm-geosite-cn", Addresses: "avm-geoip-cn", Samples: []Sample{{"百度", "https://www.baidu.com/"}}},
	{ID: LAN, Name: "本地网络", Follows: "cn"},
	// Google's list holds YouTube and Gemini, and Microsoft's holds GitHub, so
	// the narrower ones are matched first.
	{ID: "google", Name: "Google", Extra: true, Sites: "avm-geosite-google", Samples: []Sample{{"Google", "https://www.google.com/generate_204"}}, After: []string{Gemini, "youtube"}},
	{ID: "youtube", Name: "YouTube", Extra: true, Sites: "avm-geosite-youtube", Samples: []Sample{{"YouTube", "https://www.youtube.com/generate_204"}}},
	{ID: "apple", Name: "Apple", Extra: true, Sites: "avm-geosite-apple", Samples: []Sample{{"Apple", "https://www.apple.com/"}}},
	{ID: "microsoft", Name: "Microsoft", Extra: true, Sites: "avm-geosite-microsoft", Samples: []Sample{{"Microsoft", "https://www.microsoft.com/"}}, After: []string{"github"}},
	{ID: "github", Name: "GitHub", Extra: true, Sites: "avm-geosite-github", Samples: []Sample{{"GitHub", "https://github.com/"}}},
	{ID: "telegram", Name: "Telegram", Extra: true, Sites: "avm-geosite-telegram", Samples: []Sample{{"Telegram", "https://telegram.org/"}}},
	{ID: "twitter", Name: "X", Extra: true, Sites: "avm-geosite-twitter", Samples: []Sample{{"X", "https://x.com/"}}},
	{ID: "netflix", Name: "Netflix", Extra: true, Sites: "avm-geosite-netflix", Samples: []Sample{{"Netflix", "https://www.netflix.com/"}}},
	// WebRTC and other UDP that names no site (a STUN server is an address to
	// the gateway) would otherwise leave by 其他 while the page itself went out
	// by its own route, so it starts in the AI group, where the pages are.
	{ID: "udp", Name: "UDP", Follows: "claude", Network: "udp"},
	{ID: "other", Name: "其他", Samples: []Sample{{"Cloudflare", "https://cp.cloudflare.com/generate_204"}}},
}
