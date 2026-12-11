#!/bin/zsh
set -eu
cd "${0:A:h}/../gateway/rules"
curl -sSfLO https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-cn.srs
curl -sSfLO 'https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-category-ai-!cn.srs'
curl -sSfLO https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-cn.srs
