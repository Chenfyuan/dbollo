#!/usr/bin/env bash
# 把 Java、Python、Node.js 三个 SDK 的版本号统一改成同一个值。
# 发布工作流在打包前用标签里的版本号调用它，保证发出去的包和标签一致：
#   scripts/set-sdk-version.sh 1.2.0              # 三个都改
#   scripts/set-sdk-version.sh 1.2.0 python node  # 只改指定的
# 只接受 X.Y.Z 形式的正式版本号。
set -euo pipefail
VERSION="${1:-}"
if ! [[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "用法：$0 X.Y.Z（例如 1.2.0）" >&2
  exit 1
fi
shift
TARGETS="${*:-java python node}"
for t in $TARGETS; do
  case "$t" in java|python|node) ;; *) echo "不认识的 SDK：$t（只能是 java、python、node）" >&2; exit 1 ;; esac
done
want() { [[ " $TARGETS " == *" $1 "* ]]; }
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
fail=0

check() { # 名称 读到的版本号
  if [ "$2" != "$VERSION" ]; then echo "$1 的版本号没改对：读到 '$2'" >&2; fail=1; fi
}

if want java; then
  # 父 POM 和两个模块
  (cd "$ROOT/sdk/java" && mvn -B -q -ntp versions:set -DnewVersion="$VERSION" -DgenerateBackupPoms=false -DprocessAllModules=true)
  check java "$(cd "$ROOT/sdk/java" && mvn -B -q -ntp help:evaluate -Dexpression=project.version -DforceStdout 2>/dev/null)"
fi

if want python; then
  # pyproject.toml 从 __version__ 读取版本号
  f="$ROOT/sdk/python/src/dbollo/__init__.py"
  sed -i.bak -E "s/^__version__ = \".*\"/__version__ = \"$VERSION\"/" "$f" && rm -f "$f.bak"
  check python "$(sed -nE 's/^__version__ = "(.*)"/\1/p' "$f")"
fi

if want node; then
  # package.json、package-lock.json 和 User-Agent 里的 VERSION
  (cd "$ROOT/sdk/node" && npm version "$VERSION" --no-git-tag-version --allow-same-version >/dev/null)
  f="$ROOT/sdk/node/src/client.ts"
  sed -i.bak -E "s/^export const VERSION = '.*';/export const VERSION = '$VERSION';/" "$f" && rm -f "$f.bak"
  check node "$(node -p "require('$ROOT/sdk/node/package.json').version")"
  check node-VERSION "$(sed -nE "s/^export const VERSION = '(.*)';/\1/p" "$f")"
fi

[ "$fail" = 0 ] || exit 1
echo "SDK 版本号已改为 $VERSION（$TARGETS）"
