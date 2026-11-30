#!/usr/bin/env bash
# Render every Mermaid diagram in the Markdown docs with a pinned renderer
# and fail if any diagram does not parse. Needs Docker; not part of the gates.
#
# Usage: ci/check-diagrams.sh [output-dir]
#   Writes one PNG and one log per diagram (default: a temporary directory)
#   and prints each image's size; look at the images, not only the result.
set -euo pipefail
cd "$(dirname "$0")/.."

IMAGE="minlag/mermaid-cli:11.4.2"
work="${1:-$(mktemp -d)}"
mkdir -p "$work/in" "$work/out"

# One .mmd file per ```mermaid block, named <file>__NN.
python3 - "$work/in" README.md doc/*.md <<'EOF'
import pathlib, sys
out = pathlib.Path(sys.argv[1])
for name in sys.argv[2:]:
    lines = pathlib.Path(name).read_text().split("\n")
    n, i = 0, 0
    while i < len(lines):
        if lines[i].strip() == "```mermaid":
            j = i + 1
            while lines[j].strip() != "```":
                j += 1
            n += 1
            stem = name.replace("/", "_").removesuffix(".md")
            (out / f"{stem}__{n:02d}.mmd").write_text("\n".join(lines[i + 1:j]) + "\n")
            print(f"{stem}__{n:02d}: {name} line {i + 1}")
            i = j
        i += 1
EOF

# The renderer runs as an unprivileged user inside the container: it must be
# able to enter the work directory (mktemp creates it with mode 0700), read
# the inputs and write the outputs.
chmod a+rx "$work" "$work/in"
chmod a+r "$work"/in/*.mmd
chmod a+rwx "$work/out"
docker run --rm --entrypoint sh -v "$work:/work" "$IMAGE" -c '
  cd /work/in || exit 1; fail=0
  ls *.mmd >/dev/null 2>&1 || { echo "no diagrams found"; exit 1; }
  for f in *.mmd; do b=${f%.mmd}
    if /home/mermaidcli/node_modules/.bin/mmdc -p /puppeteer-config.json \
         -i "$f" -o "/work/out/$b.png" -b white -w 1200 >"/work/out/$b.log" 2>&1
    then echo "OK   $b"; else echo "FAIL $b (see out/$b.log)"; fail=$((fail+1)); fi
  done
  echo "failed: $fail"; [ "$fail" -eq 0 ]'

python3 - "$work/out" <<'EOF'
import pathlib, struct, sys
for p in sorted(pathlib.Path(sys.argv[1]).glob("*.png")):
    w, h = struct.unpack(">II", p.read_bytes()[16:24])
    print(f"{p.name}: {w} x {h}")
EOF
echo "images: $work/out"
