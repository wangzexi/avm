#!/bin/zsh
set -eu
cd "${0:A:h}/../gateway/rules"
curl -sSfLO https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-cn.srs
curl -sSfLO https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-openai.srs
curl -sSfLO https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-xai.srs
for name in google youtube apple microsoft github telegram twitter netflix; do
	curl -sSfLO https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-$name.srs
done
curl -sSfLO https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-anthropic.srs
curl -sSfLO https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-google-deepmind.srs
curl -sSfLO 'https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-category-ai-!cn.srs'
curl -sSfLO https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-cn.srs
