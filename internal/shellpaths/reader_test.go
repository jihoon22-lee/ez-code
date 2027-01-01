package shellpaths

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// world is a home folder and a few Projects next to one another. "app" is the
// one whose Session runs the commands.
type world struct {
	root, home, app string
	projects        map[string]string
}

func newWorld(t testing.TB) world {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := world{root: root, home: root + "/home", app: root + "/app", projects: map[string]string{
		root + "/app": "app", root + "/docs": "docs", root + "/auth": "auth", root + "/app/nested": "nested",
	}}
	for _, dir := range []string{"home", "app/.git", "app/web/src", "app/nested", "docs/api", "auth"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"app/a.md", "app/b.md", "app/web/src/x.ts", "docs/a.md", "docs/api/a.md"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte("fixture\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

// read is Read without its guards, so that a test shows where one fails.
func read(place Place, parts []string) (out Result) {
	out.read(place, parts)
	return out
}

// read gives the other Projects that a command uses. ROOT in it stands for the
// folder that holds them all.
func (w world) read(command string) (string, Result) {
	return w.at(Place{Dir: w.app, Home: w.home}, command)
}

func (w world) at(place Place, command string) (string, Result) {
	result := read(place, []string{strings.ReplaceAll(command, "ROOT", w.root)})
	var names []string
	look := func(path string) {
		for at := filepath.Clean(path); filepath.IsAbs(at) && at != "/"; at = filepath.Dir(at) {
			if name, found := w.projects[at]; found {
				if name != "app" && !slices.Contains(names, name) {
					names = append(names, name)
				}
				return
			}
		}
	}
	for _, path := range result.Paths {
		look(path)
	}
	for _, text := range result.Texts {
		for _, token := range Tokens(text, len(text)) {
			look(token)
		}
	}
	slices.Sort(names)
	return strings.Join(names, " "), result
}

// What the text of a command settles is known without running it.
func TestReaderFollowsACommand(t *testing.T) {
	w := newWorld(t)
	for _, tt := range []struct{ command, want string }{
		// The home folder and the current one.
		{`cat ~/x.txt`, ""},
		{`cat "$HOME/x.txt" ${HOME}/y`, ""},
		{`ls "$PWD"/web $PWD/web`, ""},
		{`cat "$PWD/../docs/a.md"`, "docs"},
		{`cat ~/../docs/a.md`, "docs"},
		{`cat $(pwd)/a.md "$(pwd -P)/b.md"`, ""},
		{`cat "$(git rev-parse --show-toplevel)/a.md"`, ""},
		{`cd web/src && cat "$(git rev-parse --show-toplevel)/../docs/a.md"`, "docs"},

		// Variables written in the same command, in their order.
		{`p=ROOT/docs; cat "$p"/a.md`, "docs"},
		{`p=ROOT/docs; p=web; cat "$p"/a.md`, ""},
		{`p=ROOT; q=$p/docs; cat "${q}/a.md"`, "docs"},
		{`p=ROOT/docs/a.md; cat "${p%/*}/api/a.md"`, "docs"},
		{`p=ROOT/docs/a.md; cat "$(dirname "$p")/b.md" "$(basename "$p")"`, "docs"},
		{`p=; cat "$p"a.md`, ""},
		{`p=web; p+=/src; ls $p`, ""},
		{`p=(a.md ROOT/docs/a.md); cat "${p[@]}"`, "docs"},
		{`set -- a.md ROOT/docs/a.md; shift; cat "$1"`, "docs"},
		{`p=ROOT/docs`, ""},
		{`export DOCS=ROOT/docs`, "docs"},
		{`GIT_DIR=ROOT/docs/.git git log`, "docs"},
		{`NODE_ENV=test pnpm exec vitest run web/src/x.test.ts`, ""},
		{`PATH="$HOME/.local/bin:$PATH" go test ./...`, ""},

		// Loops and branches: everything that can happen counts.
		{`for f in a b; do cat ROOT/docs/$f.md; done`, "docs"},
		{`for d in web ../docs; do ls $d; done`, "docs"},
		{`for f in *.md; do wc -l "$f"; done`, ""},
		{`for d in */; do (cd "$d" && ls); done`, "nested"},
		{`for ((i=0;i<3;i++)); do echo $i; cat a$i.md; done`, ""},
		{`if [ -f x ]; then d=ROOT/docs; else d=ROOT/app; fi; cat $d/a.md`, "docs"},
		{`if true; then d=web; fi; ls $d`, ""},
		{`for d in web ../docs; do cd $d; break; cd ..; done; ls a.md`, ""},
		{`for d in .. web; do cd $d; [ -f x ] && break; cd ROOT/app; done; ls docs/a.md`, "docs"},
		{`if [ -d web ]; then d=web; else d=.; fi; ls $d`, ""},
		{`case x in a) d=web;; *) d=ROOT/docs;; esac; ls $d`, "docs"},
		{`while true; do cat a.md; sleep 1; done`, ""},
		{`f() { cat "$1/a.md"; }; f ROOT/docs`, "docs"},
		{`f() { cat "$1/a.md"; }; f web`, ""},
		{`d=web; for i in 1 2; do d=$d/..; ls $d; done`, ""},

		// The folder a command runs in.
		{`cd .. && cat docs/a.md`, "docs"},
		{`cd web && cat ../a.md`, ""},
		{`cd web && cat ../../docs/a.md`, "docs"},
		{`(cd ROOT/docs); cat a.md`, "docs"},
		{`cd web || exit 1; cat ../a.md`, ""},
		{`cd web; cd src; cat ../../a.md`, ""},
		{`cd web && ls && cd - && cat a.md`, ""},
		{`pushd web >/dev/null && ls ../a.md && popd && cat a.md`, ""},
		{`cd ROOT/docs/api && ls`, "docs"},
		{`mkdir -p build/x && cd build/x && cat *.txt ../*.txt`, ""},
		{`git clone https://example.com/a ../new && cd ../new && cat *.md`, ""},
		{`git -C web log -- ../a.md`, ""},
		{`git -C ../docs log`, "docs"},
		{`DIR="$(cd "$(dirname "$0")" && pwd)"; ls "$DIR/web"`, ""},
		{`env -C ../docs ls`, "docs"},

		// What starts a program decides what its name means, and where it works.
		{`env cd web; cat ../docs/a.md`, "docs"},
		{`./cd web; cat ../docs/a.md`, "docs"},
		{`command cd web; cat ../a.md`, ""},
		{`cat() { :; }; command cat ../docs/a.md`, "docs"},
		{`cat() { :; }; env cat ../docs/a.md`, "docs"},
		{`cat() { :; }; find . -exec cat ../docs/a.md \;`, "docs"},
		{`cat() { :; }; cat ../docs/a.md`, ""},
		{`env -C .. cat docs/a.md`, "docs"},
		{`env -iC .. cat docs/a.md`, "docs"},
		{`/usr/bin/env --chdir=.. cat docs/a.md`, "docs"},
		{`../docs/bin/env true`, "docs"},
		{`sudo -D .. cat docs/a.md`, "docs"},
		{`env -S "cat ../docs/a.md"`, "docs"},
		{`env -S "bash -c" "cat ../docs/a.md"`, "docs"},
		{`tar czf a.tgz -C .. docs`, "docs"},
		{`tar -xzC ../docs -f a.tgz`, "docs"},
		{`tar czf a.tgz -C web src`, ""},
		{`tar czf a.tgz -C web src -C .. a.md`, ""},
		{`env -S "cat 'a.md' b.md"`, ""},
		{`go -C .. test ./docs/...`, "docs"},
		{`make -C web test`, ""},
		{`curl -o docs/x --output-dir .. https://example.com`, "docs"},

		// A file that the shell reads into itself.
		{`echo "cd .." > b.sh; . ./b.sh; cat docs/a.md`, "docs"},
		{`echo "cd ..; return; cd /" > b.sh; source b.sh && cat docs/a.md`, "docs"},
		{`echo "f() { cat ../docs/a.md; }" > b.sh; . ./b.sh; f`, "docs"},
		{`source <(echo "cd .."); cat docs/a.md`, "docs"},
		{`bash <(echo "cat ../docs/a.md")`, "docs"},
		{`echo "cd .." > b.sh; bash b.sh; cat docs/a.md`, ""},
		{`source .venv/bin/activate && cat a.md`, ""},

		// Commands written inside commands.
		{`bash -lc 'cat ROOT/docs/a.md'`, "docs"},
		{`bash -c 'cat "$1"' _ ../docs/a.md`, "docs"},
		{`sh -c 'cd web && cat ../a.md'`, ""},
		{`timeout 30 bash -c "cd ../docs && ls"`, "docs"},
		{`sudo -u nobody env FOO=1 nice -n 5 cat ../docs/a.md`, "docs"},
		{`x='cat ../docs/a.md'; eval "$x"`, "docs"},
		{`trap 'rm -f a.tmp' EXIT; cat a.md`, ""},
		{"bash <<'EOF'\ncd ../docs\nls\nEOF", "docs"},
		{`echo "cat ../docs/a.md" | sh`, "docs"},
		{`find . -name '*.md' -exec sh -c 'wc -l "$1"' _ {} \;`, ""},
		{`find ../docs -name '*.md' -exec wc -l {} +`, "docs"},
		{`diff <(cat a.md) <(cat ../docs/a.md)`, "docs"},
		{`tmp=$(mktemp -d); cp a.md "$tmp/"; rm -rf "$tmp"`, ""},

		// Lists that one command hands to the next.
		{`echo ../docs/a.md | xargs cat`, "docs"},
		{`echo docs | xargs -I{} cat ../{}/a.md`, "docs"},
		{`find . -name '*.md' -print0 | xargs -0 wc -l`, ""},
		{`find ../docs -name '*.md' -print0 | xargs -0rn1 wc -l`, "docs"},
		{`git ls-files -z | xargs -0 -I{} cp {} web/{}`, ""},
		{`printf '%s\n' a.md "b c.md" | xargs -d '\n' wc -l`, ""},
		{`printf 'a\nb\n' | xargs -I{} sh -c 'cd web && cat ../{}.md'`, ""},
		{`cat list | xargs -r -P 4 -L 1 echo`, ""},
		{`printf 'docs\nauth\n' | xargs -I % sh -c 'cat ../%/a.md'`, "auth docs"},
		{`git diff --name-only | xargs wc -l`, ""},
		{`git ls-files | xargs -I{} cp {} web/{}`, ""},
		{`find . -name '*.md' | xargs -n1 wc -l`, ""},
		{`printf 'a.md\n../docs/a.md\n' | xargs -n1 sh -c 'cat "$1"' _`, "docs"},
		{`timeout --signal=KILL -v 5 cat a.md`, ""},
		{`sudo -nE cat a.md`, ""},
		{`nice -10 cat a.md`, ""},
		{`curl -s 'http://localhost/{a,b}?x=[1-3]'`, ""},
		{`curl -sd '{"a": [1]}' -H 'x: {y}' localhost:3000/[1-3]`, ""},
		{`curl -s file:ROOT/docs/a.md`, "docs"},
		{`git ls-remote file:/ROOT/docs`, "docs"},
		{`npm install file:../docs`, "docs"},
		{`printf '../docs/a.md\n' > list && tar cf x.tar -T list`, "docs"},
		{`flock x sh -c 'cd .. && cat docs/a.md'`, "docs"},
		{`./run.sh 'Test(A|B)' "a sentence with ) in it"`, ""},
		{`printf 'nested/a.md\n' > list && tar cf x.tar -T list`, "nested"},
		{`docker-compose exec web sh -c 'cat "$X"'`, ""},
		{`curl -s "$BASE/items?f[a]=1" 'localhost:3000/{a,b}' api.example.com/[1-3]`, ""},
		{`echo 'cat ../docs/a.md' | sudo -s`, "docs"},
		{`su -s /bin/sh nobody -c 'cd .. && cat docs/a.md'`, "docs"},
		{`cat ../docs/a.md; echo list | xargs tar cf x.tar -T`, "docs"},
		{`ls -1d nested/x web`, "nested"},
		{`grep -5f ../docs/a.md a.md`, "docs"},
		{`grep -5e foo ../docs/a.md`, "docs"},
		{`grep -ie foo ../docs/a.md`, "docs"},
		{`grep --reg=foo ../docs/a.md`, "docs"},
		{`grep --reg=foo a.md`, ""},
		{`grep --fil=../docs/words a.md`, "docs"},
		{`grep --fil ../docs/words a.md`, "docs"},
		{`sed --expr='w ../docs/x' a.md`, "docs"},
		{`sed --expr 'w ../docs/x' a.md`, "docs"},
		{`sed --expr='s/a/b/' a.md`, ""},
		{`curl --data-bin @../docs/a.md localhost`, "docs"},
		{`curl --head file:ROOT/docs/a.md`, "docs"},
		{`printf '../docs/a.md\n' > list && tar cf x.tar --files-fr=list`, "docs"},
		{`rg -5e foo ../docs/a.md`, "docs"},
		{`sed -ne p ../docs/a.md`, "docs"},
		{`git grep -5f ../docs/a.md`, "docs"},
		{`ssh -4i ../docs/key host`, "docs"},
		{`perl -0777ne 'print' ../docs/a.md`, "docs"},
		{`tail -5c ../docs/a.md`, "docs"},
		{`bash -o pipefail -c 'cat ../docs/a.md'`, "docs"},
		{`bash +o posix ../docs/run.sh`, "docs"},
		{`bash -oc pipefail 'cat ../docs/a.md'`, "docs"},
		{`bash -oOc pipefail extglob 'cat ../docs/a.md'`, "docs"},
		{`bash +oc posix 'cat ../docs/a.md'`, "docs"},
		{`zsh -oextendedglob -c 'cat ../docs/a.md'`, "docs"},
		{`zsh -fcopipefail 'cat ../docs/a.md'`, "docs"},
		{`zsh -fco pipefail 'cat ../docs/a.md'`, "docs"},
		{`ksh -opipefail -c 'cat ../docs/a.md'`, "docs"},
		{`zsh -oextendedglob ../docs/run.sh`, "docs"},
		{`flock x zsh -opipefail -c 'cd .. && cat docs/a.md'`, "docs"},
		{`bash --rcfile x -c 'cat ../docs/a.md'`, "docs"},
		{`bash --rcfile ../docs/rc -c true`, "docs"},
		{`ls -ld nested`, "nested"},
		{`du -d1 web; du -d 1 .`, ""},
		{`watch 'cd .. && cat docs/a.md'`, "docs"},
		{`for f in $(git diff --name-only HEAD~1); do wc -l "$f"; done`, ""},
		{`find . -name '*.md' | while read -r f; do head -1 "$f"; done`, ""},
		{`while read -r f; do head -1 "$f"; done < <(find ../docs -name '*.md')`, "docs"},
		{`sed -i 's/a/b/' $(grep -rl fixture web)`, ""},
		{`cat "$(ls -t *.md | head -1)"`, ""},
		{`f=$(grep -ln fixture *.md | head -1); sed -n 1p "$f"`, ""},
		{`f=$(grep -rln fixture ../docs | head -1); sed -n 1p "$f"`, "docs"},
		{`n=$(wc -l < a.md); dd if=a.md of=b.md bs=1 skip=$((n - $OFF)) count="$((OFF * 2))"`, ""},

		// The text of a program is not a path, but it can name a folder.
		{"python3 - <<'EOF'\nprint(open('ROOT/docs/a.md').read())\nEOF", "docs"},
		{`python3 -c "print(open('../docs/a.md').read())"`, "docs"},
		{`python3 -c "print('a/b', 1/2)"`, ""},
		{`node -e "console.log(require('./package.json').version)"`, ""},
		{"cat > a.md <<'EOF'\nsee ROOT/docs/a.md\nEOF", ""},
		{"cat <<EOF >> a.md\n$NAME: ROOT/docs\nEOF", ""},

		// Words that name no path, whatever they hold.
		{"git commit -m \"$(cat <<'EOF'\nfix: ROOT/docs\n\ntext\nEOF\n)\"", ""},
		{`git commit -am "$MESSAGE"`, ""},
		{`git commit --message="see ROOT/docs"`, ""},
		{`git checkout "$BRANCH" && git push origin "$BRANCH"`, ""},
		{`git log --author="$NAME" --format='%h %s' "$FROM..HEAD"`, ""},
		{`gh pr create --title "$T" --body "see ROOT/docs"`, ""},
		{`echo "exit: $?"; echo "see ROOT/docs/a.md"; echo "$ANY"`, ""},
		{`kill $PID; sleep $N; exit $CODE`, ""},
		{`curl -s -H "Authorization: Bearer $TOKEN" "http://localhost:$PORT/api/x" | jq -r ".items[] | select(.id == \"$ID\")"`, ""},
		{`[ "$A" = "$B" ] && [[ -n $C ]] && echo same`, ""},
		{`sed -n '/start/,/end/p' a.md | awk -F/ '{print $2 "/" $3}'`, ""},
		{`grep -rn "/api/v1/$NAME" web --include='*.ts'`, ""},
		{`jq --arg v "$V" '.version = $v' package.json`, ""},
		{`docker run --rm -e TOKEN="$TOKEN" -v "$(pwd)":/app -w /app node:22 npm test`, ""},
		{`docker run -v ROOT/docs:/docs alpine ls /docs`, "docs"},
		{`go test ./... -run "$NAME" 2>&1 | tail -n "$N"`, ""},
		{`psql "postgres://localhost/x" -c "select '$X'"`, ""},
		{`ssh host "cat /etc/hosts; ls $DIR"`, ""},

		// Where it writes.
		{`echo a > ../docs/new.md`, "docs"},
		{`go build ./... 2>/dev/null >&2 || true`, ""},
		{`dd if=/dev/zero of=../docs/x bs=1 count=1`, "docs"},
		{`tar czf - web | tar xzf - -C ../docs`, "docs"},
		{`curl -o ../docs/x https://example.com/a`, "docs"},
		{`curl file://ROOT/docs/a.md`, "docs"},
		{`cat ROOT/docs/a.md ../auth/b`, "auth docs"},
		{`cat nested/a.md`, "nested"},
		{`readonly d=../docs; d=web; cat $d/a.md`, "docs"},

		// Options that name a file, wherever they are written.
		{`make -C ../docs`, "docs"},
		{`make --directory=../docs all`, "docs"},
		{`git commit -F ../docs/a.md`, "docs"},
		{`git log --output=../docs/log`, "docs"},
		{`gh pr create --title x --body-file ../docs/a.md`, "docs"},
		{`gh release upload "$TAG" ../docs/a.md`, "docs"},
		{`gh release create "$TAG" --notes "$NOTES"`, ""},
		{`gh release create "$TAG" -d nested/a.md`, "nested"},
		{`gh release create -d -p "$TAG" nested/a.md --title "$T"`, "nested"},
		{`gh release download "$TAG" -p '*.tgz' -D ../docs`, "docs"},
		{`gh pr create -d --title "$T" --body "$B" -l bug`, ""},
		{`gh pr create -d -T ../docs/a.md`, "docs"},
		{`gh gist create -d "$ABOUT" ../docs/a.md`, "docs"},
		{`gh secret set TOKEN -b "$TOKEN"`, ""},
		{`gh secret set -f ../docs/.env`, "docs"},
		{`gh api repos/x/y -F body=@../docs/a.md`, "docs"},
		{`curl -sS -d @../docs/a.md https://example.com`, "docs"},
		{`curl -F "file=@../docs/a.md;type=text/plain" https://example.com`, "docs"},
		{`curl -F 'text=<../docs/a.md' https://example.com`, "docs"},
		{`curl --data-urlencode text@../docs/a.md https://example.com`, "docs"},
		{`curl -F 'file=@"nested/a.md"' https://example.com`, "nested"},
		{`curl -F 'file=@a.md,nested/a.md' https://example.com`, "nested"},
		{`curl -F 'file=@a.md;type=text/plain,nested/a.md' https://example.com`, "nested"},
		{`curl -F 'a=b;headers=@../docs/a.md' https://example.com`, "docs"},
		{`curl -F "a=b=@../docs/a.md" -d "a=@../docs/a.md" --data-urlencode "a=@../docs/a.md" --data-raw "@../docs/a.md" https://example.com`, ""},
		{`curl -F "file=@a.md;type=$TYPE" https://example.com`, ""},
		{`curl -F 'text="see ../docs/a.md";type=text/plain' "https://example.com/{a,b}" -d '{"url":"file:///x"}'`, ""},
		{`curl -H @../docs/a.md https://example.com`, "docs"},
		{`curl -b ../docs/a.md -c a.tmp https://example.com`, "docs"},
		{`curl -b "session=$ID" -d "$BODY" -H "$HEADER" https://example.com`, ""},
		{`wget -O ../docs/a.md https://example.com`, "docs"},
		{`node -r ../docs/hook.js web/src/x.ts`, "docs"},
		{`psql -f ../docs/a.sql`, "docs"},
		{`psql -c "\\copy t from 'ROOT/docs/a.csv'"`, "docs"},
		{`sqlite3 a.db ".read ROOT/docs/a.sql"`, "docs"},
		{`awk -v "from=ROOT/docs" '{print from}' a.md`, "docs"},
		{`awk -v "n=$N" '{print n}' a.md`, ""},
		{`psql -c "select $N"`, ""},
		{`ssh -i ../docs/key host ls`, "docs"},

		// A script that the command writes is known.
		{"cat > /tmp/x.py <<'EOF'\nprint(open('ROOT/docs/a.md').read())\nEOF\npython3 /tmp/x.py", "docs"},
		{"cat > x.mjs <<'EOF'\nread('ROOT/docs/a.md')\nEOF\nnpx tsx x.mjs", "docs"},
		{"cat > x.sh <<'EOF'\ncd ..\ncat docs/a.md\nEOF\nbash x.sh", "docs"},
		{"cat > x.sh <<'EOF'\nrm -rf \"$OUT\"\nEOF\nbash x.sh", ""},
		{"cat > x.md <<'EOF'\nsee ROOT/docs/a.md\nEOF\ngit add x.md && git commit -m x", ""},
	} {
		targets, result := w.read(tt.command)
		if targets != tt.want || result.Unknown {
			t.Errorf("%s\n  projects %q uncertain=%v %q, want %q", tt.command, targets, result.Unknown, result.Expression, tt.want)
		}
	}
}

// What only running the command would tell is asked about, naming the part
// that nobody can know. The folders it does name are still found.
func TestReaderDoesNotGuess(t *testing.T) {
	w := newWorld(t)
	for _, tt := range []struct{ command, want, expression string }{
		{`rm -rf "$OUT"`, "", "$OUT"},
		{`env --chd=.. cat docs/a.md`, "", "--chd=.."},
		{`flock x sh -c 'cat "$X"'`, "", "$X"},
		{`runs --with bash sh -c 'cat "$X"'`, "", "$X"},
		{`bash --unknown x -c 'cat a.md'`, "", "--unknown"},
		{`runs --with bash sh -o pipefail -c 'cat "$X"'`, "", "$X"},
		{`sudo -i cat a.md`, "", "a.md"},
		{`sudo -iu user cat a.md`, "", "a.md"},
		{`sudo -iuuser cat a.md`, "", "a.md"},
		{`ls -1d "$X"`, "", "$X"},
		{`printf '%s\n' "$X" ../docs/a.md | xargs sh -c 'cat "$2"' _`, "", ""},
		{`timeout --unknown 5 cat a.md`, "", "--unknown"},
		{`curl -sT "{a.md,b.md}" https://example.com/`, "", "\"{a.md,b.md}\""},
		{`rm -rf "${OUT:-build}"`, "", "${OUT:-build}"},
		{`cat ROOT/docs/a.md "$OUT"`, "docs", "$OUT"},
		{`cat "ROOT/docs/$NAME"`, "docs", "$NAME"},
		{`eval "$X"`, "", "$X"},
		{`bash -c "$X"`, "", "$X"},
		{`$X a.md`, "", "$X"},
		{`read d; cat $d`, "", "$d"},
		{`cat list | while read f; do cat "$f"; done`, "", "$f"},
		{`x=ROOT/docs; x=$(pick); cat "$x"`, "", "$x"},
		{`cat "$x"; x=ROOT/app/a.md`, "", "$x"},
		{`if [ -f x ]; then d=web; fi; ls $d`, "", "$d"},
		{`(d=web); ls $d`, "", "$d"},
		{`echo a | d=web; ls $d`, "", "$d"},
		{`cd "$OUT" && ls a`, "", "$OUT"},
		{`source ./env.sh; cat "$DOCS/a"`, "", "$DOCS"},
		{`d=(web ../docs); for ((i=0;i<2;i++)); do ls "${d[$i]}"; done`, "", "${d[$i]}"},
		{`cat ~someone/a`, "", "~someone/a"},
		{`cat $(jq -r .path x.json)`, "", "$(jq -r .path x.json)"},
		{`cat "$(if a; then echo web/a; else echo ../docs/a; fi)"`, "", ""},
		{`python3 -c "open('$X')"`, "", "$X"},
		{`echo a > "$OUT"`, "", "$OUT"},
		{`GIT_DIR=$X git log`, "", "$X"},
		{`make -C "$X"`, "", "$X"},
		{`make --directory="$X" all`, "", "$X"},
		{`curl -o "$X" https://example.com`, "", "$X"},
		{`curl -so "$X" https://example.com`, "", "$X"},
		{`curl -F "file=@$X" https://example.com`, "", "$X"},
		{`curl -d "@$X" https://example.com`, "", "$X"},
		{`wget -P "$X" https://example.com`, "", "$X"},
		{`node --require "$X" a.js`, "", "$X"},
		{`git commit -F "$X"`, "", "$X"},
		{`git format-patch -o "$X" main`, "", "$X"},
		{`gh pr create --body-file "$X"`, "", "$X"},
		{`gh run download "$ID" -D "$X"`, "", "$X"},
		{`psql -f "$X"`, "", "$X"},
		{`ssh -i "$X" host`, "", "$X"},
		{`mktemp -d -p "$X"`, "", "$X"},
		{`gh release upload v1 "$X"`, "", "$X"},
		{`curl -F "file=@a.md,$X" https://example.com`, "", "$X"},
		{`exec $X; cat ../docs/a.md`, "docs", "$X"},
		{`f() { return $X; cat ../docs/a.md; }; f; ls "$OUT"`, "docs", "$OUT"},
		{`echo 'cd "$X"' > b.sh; . ./b.sh; cat a.md`, "", "a.md"},
		{"cat > b.sh <<EOF\ncd $X\nEOF\n. ./b.sh; cat a.md", "", "a.md"},
		{`env -S "$X" a.md`, "", "$X"},
		{`env -C "$X" cat a.md`, "", "$X"},
		{`cat '`, "", ""},
		{`cat ` + anyText, "", ""},
	} {
		targets, result := w.read(tt.command)
		if targets != tt.want || !result.Unknown {
			t.Errorf("%s\n  projects %q uncertain=%v, want %q and uncertain", tt.command, targets, result.Unknown, tt.want)
		}
		if tt.expression != "" && result.Expression != tt.expression {
			t.Errorf("%s\n  asked about %q, want %q", tt.command, result.Expression, tt.expression)
		}
	}
	// Without a known home folder "~" is somewhere nobody can tell.
	for _, command := range []string{`cat ~/x`, `cat "$HOME/x"`, `cd && ls`} {
		if _, result := w.at(Place{Dir: w.app}, command); !result.Unknown {
			t.Errorf("%s: known without a home folder", command)
		}
	}
}

// However long a text is, all of it is looked at. One with too much in it to
// keep is asked about.
func TestReaderLooksAtAllOfAText(t *testing.T) {
	w := newWorld(t)
	filler := strings.Repeat("print('some/words of no meaning')\n", 600)
	for _, command := range []string{
		"python3 - <<'EOF'\n" + filler + "open('ROOT/docs/a.md')\nEOF",
		"cat > x.py <<'EOF'\n" + filler + "open('ROOT/docs/a.md')\nEOF\npython3 x.py",
		"node -e \"" + strings.ReplaceAll(filler, "\n", ";") + "read('ROOT/docs/a.md')\"",
	} {
		if targets, result := w.read(command); targets != "docs" || result.Unknown {
			t.Errorf("%.40s…: projects %q uncertain=%v", command, targets, result.Unknown)
		}
	}
	var many strings.Builder
	for i := range 300 {
		fmt.Fprintf(&many, "python3 -c 'print(%d)'; ", i)
	}
	if _, result := w.read(many.String() + "python3 -c \"open('ROOT/docs/a.md')\""); !result.Unknown {
		t.Error("texts that were not kept are not asked about")
	}
	// A script that is written first is no way around that.
	script := strings.Repeat("true\n", maxSteps) + "cat ../docs/a.md\n"
	for _, start := range []string{"bash x.sh", ". ./x.sh", "chmod +x x.sh; ./x.sh"} {
		if _, result := w.read("cat > x.sh <<'EOF'\n" + script + "EOF\n" + start); !result.Unknown {
			t.Errorf("%s: what was not read is not asked about", start)
		}
	}
}

// A command can be given the folder it starts in. The pieces that OpenCode
// asks about do not say so, and leave out "cd".
func TestReaderUsesTheWholeCommand(t *testing.T) {
	w := newWorld(t)
	for _, tt := range []struct {
		name, command, workdir, piece, want string
		uncertain                           bool
	}{
		{"a folder below", "cat ../a.md", "web", "cat ../a.md", "", false},
		{"a folder above", "cat docs/a.md", w.root, "cat docs/a.md", "docs", false},
		{"cd in front", "cd .. && cat docs/a.md", "", "cat docs/a.md", "docs", false},
		{"an assignment in front", "d=../docs; cat $d/a.md", "", "cat $d/a.md", "docs", false},
		{"the home folder", "ls", "~/x", "ls", "", false},
		{"another machine", "ls", "gpu:~/x", "ls", "", true},
		{"this machine by its name", "cat docs/a.md", "local:" + w.root, "cat docs/a.md", "docs", false},
		// Another plugin changed the command after it was seen.
		{"another command", "ls", "", "cat ../docs/a.md", "docs", false},
	} {
		place := Place{Dir: w.app, Home: w.home, Command: tt.command, Workdir: tt.workdir}
		targets, result := w.at(place, tt.piece)
		if targets != tt.want || result.Unknown != tt.uncertain {
			t.Errorf("%s: projects %q uncertain=%v, want %q uncertain=%v", tt.name, targets, result.Unknown, tt.want, tt.uncertain)
		}
	}
}

// A path in a program begins where the program runs.
func TestReaderTellsWhereAProgramRuns(t *testing.T) {
	w := newWorld(t)
	for _, tt := range []struct {
		command, workdir string
		want             []string
		uncertain        bool
	}{
		{`python3 -c 'open("a/b")'`, "", []string{"app"}, false},
		{`python3 -c 'open("a/b")'`, "web", []string{"app/web"}, false},
		{`cd web && python3 -c 'open("a/b")'`, "", []string{"app/web"}, false},
		{`cd api && python3 -c 'open("a/b")'`, "../docs", []string{"docs/api"}, false},
		{`node -e 'read("a/b")'; cd web; node -e 'read("a/b")'`, "", []string{"app", "app/web"}, false},
		{`for d in web nested; do (cd $d && node -e 'read("a/b")'); done`, "", []string{"app/web", "app/nested"}, false},
		{`cat "a/$X"`, "", []string{"app"}, true},
		{`cat a/b`, "", nil, false},
		// Without a value the shell stays where it is.
		{`cd "$X" && python3 -c 'open("a/b")'`, "", []string{"app"}, true},
	} {
		_, result := w.at(Place{Dir: w.app, Home: w.home, Workdir: tt.workdir}, tt.command)
		var got []string
		for _, folder := range result.Folders {
			got = append(got, strings.TrimPrefix(folder, w.root+"/"))
		}
		if !slices.Equal(got, tt.want) || result.Unknown != tt.uncertain {
			t.Errorf("%s in %q: %q uncertain=%v, want %q uncertain=%v", tt.command, tt.workdir, got, result.Unknown, tt.want, tt.uncertain)
		}
	}
}

// A command can be made to take very long to read. It is asked about instead.
func TestReaderGivesUp(t *testing.T) {
	w := newWorld(t)
	nested := "cat a.md"
	for range 40 {
		nested = "for a in 1 2 3 4 5 6 7 8; do " + nested + "; b=$b$a; done"
	}
	for name, command := range map[string]string{
		"nested loops": nested,
		"recursion":    `f() { f; f; }; f`,
		"growing":      `x=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa; ` + strings.Repeat(`x=$x$x$x$x$x$x$x$x; `, 30) + `cat $x`,
		"braces":       `cat {1..1000}{1..1000}{1..1000}`,
		"long":         "cat " + strings.Repeat("a", 65<<10),
	} {
		started := time.Now()
		if _, result := w.read(command); !result.Unknown {
			t.Errorf("%s: not asked about", name)
		}
		took := time.Since(started)
		t.Logf("%s: %s", name, took.Round(time.Millisecond))
		if took > 2*time.Second {
			t.Errorf("%s: took %s", name, took)
		}
	}
}

// Whatever the text is, the reader comes to an end.
func FuzzRead(f *testing.F) {
	for _, command := range []string{
		`cat ../docs/a.md "$X" ""`, `for i in a b; do cd $i && cat "${x[$i]}"; done`, "cat <<'EOF' > x.sh\ncd ..\nEOF\n. ./x.sh", `env -S "a b" -- - ''`,
		`tar -xzC .. '' -`, `echo a | xargs -I{} sh -c 'cat {}'`, `curl -F 'a=@"b\"c",d;type=x' -d @x`, `gh release create -d v1 x`, `git -C .. log -- ""`,
		`find . -exec sh -c '"$0"' {} \;`, `x=(a b); x+=(c); echo "${x[@]:1:1}" ${x%%b*} ~+`, `printf '%s' - | while read -r a b; do ls $a; done`, `[[ -f $x && ! ( a -nt b ) ]]`,
		`f() { shift; "$@"; }; f a ../docs`, `trap 'x' EXIT; set -- a b; shift 3; echo $1$9`, `a=$((1/0)) b=$(<x) c=$(( ${#x} ))`, `mktemp -p .. ''`, `case $x in a|b) ;; *) exit;; esac`,
	} {
		f.Add(command)
	}
	place := Place{Dir: f.TempDir(), Home: f.TempDir()}
	f.Fuzz(func(t *testing.T, command string) {
		done := make(chan bool, 1)
		go func() {
			read(place, []string{command})
			done <- true
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("it takes too long")
		}
	})
}
