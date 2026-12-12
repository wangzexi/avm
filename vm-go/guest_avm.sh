#!/bin/sh
# The avm command inside the guest. AVM installs and updates it.

usage() {
	cat <<'HELP'
avm：在子电脑里操作外面那台电脑（宿主 Mac）

用法
  avm host "命令"          在宿主上用 zsh 执行一行命令，支持管道和重定向
  avm host 程序 参数...     在宿主上直接运行一个程序，参数原样传递
  avm screen list           列出宿主的屏幕，第 1 块是主屏幕
  avm screen shot [文件]    截取宿主的屏幕，存成 PNG（默认 /tmp/avm-screen.png）
  avm screen click X Y      单击。坐标就是截图上的像素位置
  avm screen double X Y     双击
  avm screen right X Y      右键单击
  avm screen move X Y       移动鼠标
  avm screen drag X1 Y1 X2 Y2   按住拖动
  avm screen scroll N       在鼠标处滚动，正数向上，负数向下
  avm screen type "文字"    输入文字
  avm screen key cmd+c      按键，如 return、esc、tab、cmd+shift+t
  avm screen -d 2 ...       操作第 2 块屏幕：截图和坐标都以这块屏幕为准
  avm help                 显示这段说明

例子
  avm host "sw_vers"
  avm host "ls ~/Desktop"
  avm host open -a Safari https://example.com
  avm host osascript -e 'display notification "做完了"'

注意
  命令在宿主用户的主目录里执行，没有标准输入，最长 10 分钟。
  结束后一次性返回输出，退出码和宿主上的一致。
  宿主共享的文件夹在这里的路径和宿主一样（主目录之外的在 /Users/Shared），
  读写文件直接用它，不必经过 avm host。
  需要在宿主的「子电脑设置 → 电脑互通」里打开「子电脑操作这台电脑」。
  avm screen 还需要用户在同一页开启「屏幕录制」和「辅助功能」两项权限。
HELP
}

case "${1:-help}" in
help | -h | --help) usage; exit 0 ;;
host) endpoint=exec; shift ;;
screen) endpoint=screen; shift ;;
*) usage >&2; exit 2 ;;
esac
[ $# -gt 0 ] || { usage >&2; exit 2; }
picture=
display=
if [ "$endpoint" = screen ]; then
	if [ "$1" = -d ] && [ $# -ge 3 ]; then
		display=$2
		shift 2
	fi
	if [ "$1" = shot ]; then
		picture=${2:-/tmp/avm-screen${display:+-$display}.png}
		set -- shot
	fi
	[ -z "$display" ] || set -- -d "$display" "$@"
fi

config="$HOME/.config/avm/host"
if [ ! -r "$config" ]; then
	echo 'avm: 宿主没有允许子电脑操作它。请让用户在「子电脑设置 → 电脑互通」里打开。' >&2
	exit 1
fi
{ read -r url; read -r token; } <"$config"
url=${url%/exec}/$endpoint

left=$#
while [ "$left" -gt 0 ]; do
	argument=$1
	shift
	set -- "$@" --data-urlencode "arg=$argument"
	left=$((left - 1))
done

tmp=$(mktemp -d) || exit 1
trap 'rm -rf "$tmp"' EXIT
# The token goes in on stdin, where other processes cannot read it.
code=$(printf 'header = "Authorization: Bearer %s"\n' "$token" |
	/usr/bin/curl -q -K - --noproxy '*' -sS -m 610 -D "$tmp/head" -o "$tmp/body" -w '%{http_code}' "$@" "$url") || {
	# macOS reports a refused local network permission as an unreachable host.
	echo 'avm: 连不上宿主。请在子电脑的「系统设置 → 隐私与安全性 → 本地网络」里允许当前应用。' >&2
	exit 1
}
status=$(tr -d '\r' <"$tmp/head" | awk 'tolower($1) == "x-avm-status:" { print $2 }')
if [ "$code" = 200 ] && [ "$status" = 0 ] && [ -n "$picture" ]; then
	cp "$tmp/body" "$picture" && echo "$picture" || exit 1
	screens=$(tr -d '\r' <"$tmp/head" | awk 'tolower($1) == "x-avm-screens:" { print $2 }')
	if [ -z "$display" ] && [ "${screens:-1}" -gt 1 ]; then
		echo "avm: 宿主有 $screens 块屏幕，这张是主屏幕；看别的用 avm screen -d 2 shot" >&2
	fi
	exit 0
fi
cat "$tmp/body"
[ "$code" = 200 ] || exit 1
exit "${status:-1}"
