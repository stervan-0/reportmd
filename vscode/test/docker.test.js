// Docker で reportmd を実行する（設定 reportmd.docker.enabled）ときの、拡張機能の動作のテスト。
// 本物の docker の代わりに、受け取った引数を記録して reportmd のふりをするスクリプト（偽の docker）を PATH に置く。
//   - docker run：--mount で見せたフォルダと -w から、文書のフォルダを求め、build なら PDF を作る。
//     環境変数 FAKE_DOCKER で、イメージがない・Docker が動いていないふりもする
//     quote-daemon なら、reportmd が、Docker が動いていないときの文言（FAKE_DOCKER_QUOTE）を含むエラーを出して終わるふり
//     slow-check なら、SIGTERM を受け取るまで終わらず、受け取ったら本物の docker run のように終了コード 143 で終わる
//   - docker kill：受け取った引数を記録するだけ
// 偽の docker はシェルスクリプトなので、Windows では飛ばす。
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { createMock, install } = require('./vscode-mock');

const skip = process.platform === 'win32' ? '偽の docker（シェルスクリプト）を使うため、Windows では飛ばす' : false;

const FAKE_DOCKER = `#!/bin/sh
printf '%s\\n' "$*" >> "$FAKE_DOCKER_LOG"
case "$1" in
  kill) exit 0 ;;
esac
case "$FAKE_DOCKER" in
  no-image) echo "docker: Error response from daemon: No such image: reportmd:latest" >&2; exit 125 ;;
  slow-check) trap 'exit 143' TERM; while :; do sleep 0.1; done ;;
  docker-error) echo "docker: invalid reference format: repository name must be lowercase." >&2; exit 125 ;;
  quote-daemon) echo "$FAKE_DOCKER_QUOTE" >&2; exit 1 ;;
  no-daemon) echo "failed to connect to the docker API at unix:///var/run/docker.sock; check if the path is correct and if the daemon is running" >&2; exit 1 ;;
esac
source= work=
while [ $# -gt 0 ]; do
  case "$1" in
    --mount) source=$(printf '%s' "$2" | sed 's/^type=bind,source=//; s/,target=\\/work$//'); shift 2 ;;
    -w) work=$2; shift 2 ;;
    --name|--pull|--user) shift 2 ;;
    run|--rm|-i|--init) shift ;;
    *) break ;;
  esac
done
shift # イメージ
dir="$source\${work#/work}"
name=$(basename "$2" .reportmd)
case "$1" in
  check) exit 0 ;;
  build) : > "$dir/$name.pdf"; echo "$name.pdf を出力しました"; exit 0 ;;
  watch) : > "$dir/$name.pdf"; echo "$name.pdf を出力しました"; cat > /dev/null; exit 0 ;;
esac
exit 2
`;

async function waitFor(condition, what, timeout = 10000) {
  const start = Date.now();
  while (!condition()) {
    if (Date.now() - start > timeout) throw new Error(`待ちきれませんでした: ${what}`);
    await new Promise((r) => setTimeout(r, 50));
  }
}

test('Docker で実行する', { skip }, async (t) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'reportmd-docker-'));
  const bin = path.join(root, 'bin');
  const ws = path.join(root, 'ワークスペース');
  const dir = path.join(ws, '第1回');
  fs.mkdirSync(bin);
  fs.mkdirSync(dir, { recursive: true });
  fs.writeFileSync(path.join(bin, 'docker'), FAKE_DOCKER, { mode: 0o755 });
  const logFile = path.join(root, 'docker.log');
  fs.writeFileSync(logFile, '');
  const savedPath = process.env.PATH;
  process.env.PATH = `${bin}${path.delimiter}${savedPath}`;
  process.env.FAKE_DOCKER_LOG = logFile;
  delete process.env.FAKE_DOCKER;

  const mock = createMock();
  install(mock.vscode);
  mock.settings['docker.enabled'] = true;
  mock.settings.path = '/nonexistent/reportmd'; // Docker のときは使わない
  mock.settings.openPdf = 'none';
  mock.vscode.workspace.workspaceFolders.push({ uri: mock.vscode.Uri.file(ws) });
  const extension = require('../extension');
  extension.activate({ subscriptions: [], extensionUri: mock.vscode.Uri.file(path.join(__dirname, '..')) });
  t.after(() => {
    extension.deactivate();
    process.env.PATH = savedPath;
    fs.rmSync(root, { recursive: true, force: true });
  });

  const calls = () => fs.readFileSync(logFile, 'utf8').split('\n').filter((l) => l !== '');
  const write = (name, text) => {
    fs.writeFileSync(path.join(dir, name), text);
    return path.join(dir, name);
  };
  const open = async (file) => {
    const doc = new mock.TextDocument(file);
    mock.vscode.workspace.textDocuments.push(doc);
    mock.vscode.window.activeTextEditor = { document: doc };
    await mock.events.open.fire(doc);
    return doc;
  };
  const errors = () => mock.record.messages.filter((m) => m.kind === 'error').map((m) => m.text);

  await t.test('ワークスペースのフォルダを /work に見せ、文書のフォルダで reportmd を実行する', async () => {
    const file = write('a.reportmd', '本文\n');
    await open(file);
    const [run] = calls();
    const user = `${process.getuid()}:${process.getgid()}`;
    assert.match(run, /^run --rm -i --init --pull never --name reportmd-vscode-\d+-[0-9a-f]{12} /);
    assert.ok(run.endsWith(`--mount type=bind,source=${ws},target=/work -w /work/第1回 --user ${user} reportmd check a.reportmd`), run);
    assert.deepStrictEqual(errors(), []);
  });

  await t.test('PDF を生成し、openPdf が external なら、拡張機能が PDF を開く（--open は付けない）', async () => {
    mock.settings.openPdf = 'external';
    const file = write('b.reportmd', '本文\n');
    await open(file);
    fs.writeFileSync(logFile, '');
    await mock.commands.get('reportmd.build')();
    const [run] = calls();
    assert.ok(run.endsWith('reportmd build b.reportmd'), run);
    assert.ok(fs.existsSync(path.join(dir, 'b.pdf')));
    assert.deepStrictEqual(mock.record.opened, [path.join(dir, 'b.pdf')]);
    mock.settings.openPdf = 'none';
  });

  await t.test('監視を止めると、docker kill でコンテナも止める', async () => {
    mock.settings.openPdf = 'external';
    mock.record.opened.length = 0;
    const file = write('c.reportmd', '本文\n');
    await open(file);
    fs.writeFileSync(logFile, '');
    await mock.commands.get('reportmd.watch')();
    const { watches } = extension._test;
    const child = watches.get(file).process;
    await waitFor(() => mock.record.opened.length === 1, 'PDF を開く');
    assert.deepStrictEqual(mock.record.opened, [path.join(dir, 'c.pdf')]);
    const [run] = calls();
    assert.ok(run.endsWith('reportmd watch c.reportmd --stdin'), run);
    const name = run.split(' ')[run.split(' ').indexOf('--name') + 1];

    await mock.commands.get('reportmd.stopWatch')();
    await waitFor(() => calls().includes(`kill ${name}`), 'docker kill');
    await waitFor(() => child.exitCode !== null || child.signalCode !== null, '監視のプロセスの終了');
    mock.settings.openPdf = 'none';
  });

  await t.test('止めた check は、終了コード 143 で終わっても（signal が null でも）結果を使わない', async () => {
    const file = write('e.reportmd', '本文\n');
    const doc = await open(file);
    fs.writeFileSync(logFile, '');
    mock.record.messages.length = 0;
    process.env.FAKE_DOCKER = 'slow-check';
    const first = mock.commands.get('reportmd.check')();
    await waitFor(() => calls().some((l) => l.endsWith('reportmd check e.reportmd')), '1回目の check の開始');
    delete process.env.FAKE_DOCKER;
    // 次の check が、終わっていない1回目の check を止める
    await mock.events.save.fire(doc);
    await first;
    assert.ok(calls().some((l) => l.startsWith('kill ')), calls().join('\n'));
    assert.deepStrictEqual(mock.record.messages.filter((m) => m.kind !== 'status'), []);
  });

  await t.test('イメージがない・Docker が動いていないことを知らせる', async () => {
    const file = write('d.reportmd', '本文\n');
    process.env.FAKE_DOCKER = 'no-image';
    await open(file);
    assert.deepStrictEqual(errors(), [
      'Docker のイメージ reportmd がありません。reportmd のリポジトリのフォルダで docker build -t reportmd . を実行して、イメージを作ってください。',
    ]);
    assert.deepStrictEqual(mock.diagnostics.get(file) || [], []);
    // 同じ通知は1回だけ
    await mock.events.save.fire(new mock.TextDocument(file));
    assert.strictEqual(errors().length, 1);

    process.env.FAKE_DOCKER = 'no-daemon';
    await mock.events.save.fire(new mock.TextDocument(file));
    assert.strictEqual(errors()[1], 'Docker が動いていません。Docker（Docker Desktop）を起動してください。');

    // 動かせるようになったら、また止まったときに、もう一度知らせる
    delete process.env.FAKE_DOCKER;
    await mock.events.save.fire(new mock.TextDocument(file));
    process.env.FAKE_DOCKER = 'no-daemon';
    await mock.events.save.fire(new mock.TextDocument(file));
    assert.strictEqual(errors().length, 3);

    // そのほかの docker run の失敗は、出力パネルに docker のエラーを書いて知らせる
    process.env.FAKE_DOCKER = 'docker-error';
    await mock.events.save.fire(new mock.TextDocument(file));
    assert.strictEqual(errors()[3], 'Docker で reportmd を実行できませんでした（docker のエラーは「出力」パネルにあります）。');
    assert.match(mock.record.output.join(''), /invalid reference format/);
    delete process.env.FAKE_DOCKER;
  });

  await t.test('止めた check では、Docker が動いていないことを、また知らせる状態に戻さない', async () => {
    const file = write('g.reportmd', '本文\n');
    const doc = await open(file);
    process.env.FAKE_DOCKER = 'no-daemon';
    await mock.events.save.fire(doc);
    const before = errors().length;
    assert.strictEqual(errors().at(-1), 'Docker が動いていません。Docker（Docker Desktop）を起動してください。');
    fs.writeFileSync(logFile, '');
    process.env.FAKE_DOCKER = 'slow-check';
    const first = mock.commands.get('reportmd.check')();
    await waitFor(() => calls().some((l) => l.endsWith('reportmd check g.reportmd')), '1回目の check の開始');
    // 次の check（Docker は動いていない）が、1回目の check を止める
    process.env.FAKE_DOCKER = 'no-daemon';
    await mock.events.save.fire(doc);
    await first;
    await mock.events.save.fire(doc);
    delete process.env.FAKE_DOCKER;
    assert.deepStrictEqual(errors().slice(before), []);
  });

  await t.test('reportmd の出力に Docker の問題の文言があっても、Docker の問題とは知らせない', async () => {
    const file = write('f.reportmd', '本文\n');
    await open(file);
    const before = errors().length;
    process.env.FAKE_DOCKER = 'quote-daemon';
    for (const quote of [
      'f.reportmd:1: error: Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?',
      'f.reportmd:1: error: permission denied while trying to connect to the docker API at unix:///var/run/docker.sock',
    ]) {
      process.env.FAKE_DOCKER_QUOTE = quote;
      await mock.events.save.fire(new mock.TextDocument(file));
    }
    delete process.env.FAKE_DOCKER;
    delete process.env.FAKE_DOCKER_QUOTE;
    assert.deepStrictEqual(errors().slice(before), []);
  });

  await t.test('監視で docker run が失敗したら、プレビューにエラーを表示する', async () => {
    process.env.FAKE_DOCKER = 'docker-error';
    const file = write('e.reportmd', '本文\n');
    await open(file);
    await mock.commands.get('reportmd.preview')();
    const panel = mock.record.panels.find((p) => p.title === 'プレビュー: e.pdf');
    await panel.receive({ type: 'ready' });
    await waitFor(() => !extension._test.watches.has(file), '監視の終了');
    await waitFor(() => panel.messages.some((m) => m.type === 'status' && m.kind === 'error'), 'エラーの表示');
    panel.dispose();
    delete process.env.FAKE_DOCKER;
  });

  await t.test('使えないイメージの名前は、docker に渡さない', async () => {
    mock.settings['docker.image'] = '--privileged';
    fs.writeFileSync(logFile, '');
    await mock.commands.get('reportmd.check')();
    assert.deepStrictEqual(calls(), []);
    assert.match(errors().at(-1), /reportmd\.docker\.image（--privileged）は、Docker のイメージの名前として使えません/);
    delete mock.settings['docker.image'];
  });

  await t.test('docker が見つからないことを知らせる', async () => {
    process.env.PATH = '/nonexistent';
    await mock.commands.get('reportmd.check')();
    process.env.PATH = `${bin}${path.delimiter}${savedPath}`;
    assert.match(errors().at(-1), /^docker コマンドが見つかりません/);
  });
});
