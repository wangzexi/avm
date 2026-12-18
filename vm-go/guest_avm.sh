#!/bin/sh
# The avm command inside the guest. AVM installs and updates it.

usage() {
	cat <<'HELP'
avm：在子电脑里操作外面那台电脑（主电脑 Mac）

用法
  avm host "命令"          在主电脑上用 zsh 执行一行命令，支持管道和重定向
  avm host 程序 参数...     在主电脑上直接运行一个程序，参数原样传递
  avm host screen list           列出主电脑的屏幕，第 1 块是主屏幕
  avm host screen shot [文件]    截取主电脑的屏幕，存成 PNG（默认 /tmp/avm-screen.png）
  avm host screen click X Y      单击。坐标就是截图上的像素位置
  avm host screen double X Y     双击
  avm host screen right X Y      右键单击
  avm host screen move X Y       移动鼠标
  avm host screen drag X1 Y1 X2 Y2   按住拖动
  avm host screen scroll N       在鼠标处滚动，正数向上，负数向下
  avm host screen type "文字"    输入文字
  avm host screen key cmd+c      按键，如 return、esc、tab、cmd+shift+t
  avm host screen -d 2 ...       操作第 2 块屏幕：截图和坐标都以这块屏幕为准
  avm help                 显示这段说明

例子
  avm host "sw_vers"
  avm host "ls ~/Desktop"
  avm host open -a Safari https://example.com
  avm host osascript -e 'display notification "做完了"'

注意
  命令在主电脑用户的主目录里用 zsh 执行，和在主电脑上直接运行一样：
  标准输入、输出和错误实时传递，管道、重定向、交互程序（vim、gh auth login）
  都能用，没有时间和大小限制，Ctrl-C 和窗口大小变化也会传过去，退出码一致。
  路径和环境不做任何转换，原样在主电脑上解释。
  主电脑共享的文件夹在这里的路径和主电脑一样（主目录之外的在 /Users/Shared），
  读写文件直接用它，不必经过 avm host。
  请在主电脑的「子电脑设置 → 互联互通 → 子电脑控制主电脑」开启对应功能。
  avm host 需要「运行命令」。avm host screen 需要「查看和操作屏幕」。
  使用截图或键鼠输入时，请分别授予「屏幕录制」或「辅助功能」权限。
HELP
}

case "${1:-help}" in
help | -h | --help) usage; exit 0 ;;
host)
	endpoint=exec
	shift
	if [ "$#" -ge 2 ] && [ "$1" = screen ]; then endpoint=screen; shift; fi
	;;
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
	capability=运行命令
	[ "$endpoint" = exec ] || capability=查看和操作屏幕
	echo "avm: 请让用户在主电脑的「互联互通 → 子电脑控制主电脑」开启「$capability」。" >&2
	exit 1
fi
if [ "$endpoint" = exec ]; then
	# The program is read from fd 3 so that standard input stays the command's.
	exec /usr/bin/perl /dev/fd/3 "$@" 3<<'PERL'
use strict;
use warnings;
use IO::Socket::INET;
use IO::Select;
use JSON::PP;
use POSIX qw(:termios_h);

sub fail { print STDERR $_[0]; exit 1 }

open(my $cf, '<', "$ENV{HOME}/.config/avm/host") or fail("avm: 主电脑没有允许子电脑运行命令。\n");
my @lines = <$cf>;
chomp @lines;
my ($token, $address) = @lines[1, 2];
fail("avm: 子电脑里的 avm 还没更新完，请几秒后再试。\n")
	unless defined $address && $address =~ /^([A-Za-z0-9.-]+):([0-9]+)$/;
my ($peer, $port) = ($1, $2);

my $tty = (-t STDIN && -t STDOUT) ? 1 : 0;
sub window {
	my $size = "\0" x 8;
	ioctl(STDIN, 0x40087468, $size) or return (24, 80);    # TIOCGWINSZ
	my ($rows, $cols) = unpack('SS', $size);
	return ($rows || 24, $cols || 80);
}

my $sock = IO::Socket::INET->new(PeerAddr => $peer, PeerPort => $port, Proto => 'tcp', Timeout => 10)
	or fail("avm: 连不上主电脑。请在子电脑的「系统设置 → 隐私与安全性 → 本地网络」里允许当前应用。\n");
binmode $sock;

sub write_all {
	my ($fh, $data) = @_;
	while (length $data) {
		my $n = syswrite($fh, $data);
		if (!defined $n) {
			next if $!{EINTR} || $!{EAGAIN};
			return 0;
		}
		substr($data, 0, $n, '');
	}
	return 1;
}

# The arguments are bytes, which the host reads as UTF-8; latin1 keeps them as they are.
my ($rows, $cols) = $tty ? window() : (0, 0);
my $hello = JSON::PP->new->latin1->encode({
	token => $token,
	argv  => [@ARGV],
	tty   => $tty ? { rows => $rows + 0, cols => $cols + 0 } : undef,
	term  => defined $ENV{TERM} ? $ENV{TERM} : '',
});
write_all($sock, pack('a1N', 'H', length $hello) . $hello)
	or fail("avm: 连不上主电脑。\n");
$sock->blocking(0);

# A terminal sends every key as it is, and the host's terminal does the rest.
my $saved;
if ($tty) {
	$saved = POSIX::Termios->new;
	$saved->getattr(0);
	my $raw = POSIX::Termios->new;
	$raw->getattr(0);
	$raw->setiflag($raw->getiflag & ~(BRKINT | ICRNL | INPCK | ISTRIP | IXON | INLCR | IGNCR));
	$raw->setoflag($raw->getoflag & ~OPOST);
	$raw->setlflag($raw->getlflag & ~(ECHO | ICANON | IEXTEN | ISIG));
	$raw->setcc(VMIN, 1);
	$raw->setcc(VTIME, 0);
	$raw->setattr(0, TCSANOW);
}
sub finish {
	$saved->setattr(0, TCSANOW) if $saved;
	exit $_[0];
}
END { $saved->setattr(0, TCSANOW) if $saved }

my %pending;
$SIG{WINCH} = sub { $pending{WINCH} = 1 };
for my $name (qw(INT TERM HUP QUIT)) {
	$SIG{$name} = sub { $pending{$name} = 1 };
}

my $out = '';       # frames for the host that it has not taken yet
my $in  = '';       # what has come from the host
my $stdin_open = 1;
my $readers = IO::Select->new($sock, \*STDIN);

sub queue {
	my ($kind, $data) = @_;
	$out .= pack('a1N', $kind, length $data) . $data;
}

while (1) {
	if (delete $pending{WINCH} && $tty) {
		my ($r, $c) = window();
		queue('W', pack('nn', $r, $c));
	}
	for my $name (qw(INT TERM HUP QUIT)) {
		queue('S', $name) if delete $pending{$name};
	}
	my $writers = length $out ? IO::Select->new($sock) : undef;
	# Stop reading input while a lot of it is waiting, so the host's replies
	# are still read and a command that answers as it reads cannot jam the line.
	$readers->remove(\*STDIN) if !$stdin_open || length($out) > (1 << 20);
	$readers->add(\*STDIN) if $stdin_open && length($out) <= (1 << 20) && !$readers->exists(\*STDIN);
	my ($can_read, $can_write) = IO::Select->select($readers, $writers, undef, 0.5);
	next unless $can_read || $can_write;

	if ($can_write && @$can_write && length $out) {
		my $n = syswrite($sock, $out);
		if (defined $n) {
			substr($out, 0, $n, '');
		} elsif (!$!{EINTR} && !$!{EAGAIN}) {
			print STDERR "avm: 与主电脑的连接断了\n";
			finish(1);
		}
	}
	for my $fh (@{ $can_read || [] }) {
		if (fileno($fh) == fileno($sock)) {
			my $n = sysread($sock, my $chunk, 65536);
			if (!defined $n) {
				next if $!{EINTR} || $!{EAGAIN};
				$n = 0;
			}
			if ($n == 0) {
				print STDERR "avm: 与主电脑的连接断了\n";
				finish(1);
			}
			$in .= $chunk;
			while (length($in) >= 5) {
				my ($kind, $length) = unpack('a1N', $in);
				last if length($in) < 5 + $length;
				my $payload = substr($in, 5, $length);
				substr($in, 0, 5 + $length, '');
				if ($kind eq 'O') {
					write_all(\*STDOUT, $payload) or finish(1);
				} elsif ($kind eq 'R') {
					write_all(\*STDERR, $payload);
				} elsif ($kind eq 'X') {
					finish(unpack('N', $payload));
				} elsif ($kind eq 'M') {
					print STDERR $payload;
					finish(1);
				}
			}
		} else {
			my $n = sysread(STDIN, my $data, 65536);
			if (!defined $n) {
				next if $!{EINTR} || $!{EAGAIN};
				$n = 0;
			}
			if ($n == 0) {
				$stdin_open = 0;
				# A terminal has no end of input to send.
				queue('E', '') unless $tty;
			} else {
				queue('I', $data);
			}
		}
	}
}
PERL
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
	echo 'avm: 连不上主电脑。请在子电脑的「系统设置 → 隐私与安全性 → 本地网络」里允许当前应用。' >&2
	exit 1
}
status=$(tr -d '\r' <"$tmp/head" | awk 'tolower($1) == "x-avm-status:" { print $2 }')
if [ "$code" = 200 ] && [ "$status" = 0 ] && [ -n "$picture" ]; then
	cp "$tmp/body" "$picture" && echo "$picture" || exit 1
	screens=$(tr -d '\r' <"$tmp/head" | awk 'tolower($1) == "x-avm-screens:" { print $2 }')
	if [ -z "$display" ] && [ "${screens:-1}" -gt 1 ]; then
		echo "avm: 主电脑有 $screens 块屏幕，这张是主屏幕；看别的用 avm host screen -d 2 shot" >&2
	fi
	exit 0
fi
cat "$tmp/body"
[ "$code" = 200 ] || exit 1
exit "${status:-1}"
