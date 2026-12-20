// reportmd の VS Code 拡張機能。
//   - 保存するたびに reportmd check を実行し、エラー・警告を波線と「問題」パネルに表示する
//   - PDF の生成（build）と、変更のたびに生成し直す監視（watch）を、ボタンとコマンドから実行する
//   - 生成した PDF を、VS Code の中のプレビュー（preview.js）に表示する
// reportmd 本体（コマンド）を呼び出すだけで、文書の変換はすべて本体が行う。
// 設定 reportmd.docker.enabled が有効なら、reportmd を Docker のイメージの中で実行する（docker run）。
'use strict';

const vscode = require('vscode');
const cp = require('node:child_process');
const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { parseDiagnostics, referencesIn, findReferences, settingKeyIn, findSettingKey } = require('./lib/output');
const {
  wslLocation,
  commandLine,
  resolveExecutable,
  wslExecutable,
  isNotFound,
  validDockerImage,
  dockerRun,
  resolveDocker,
  dockerFailure,
  DOCKER_WSL_SCRIPT,
} = require('./lib/command');
const { Preview, VIEW_TYPE } = require('./preview');

// check が使う設定ファイル（共通の設定と、PDF の設定。check は PDF の設定で調べる）
const SETTING_FILES = ['setting.json', 'setting.pdf.json'];

let output; // 出力パネル（reportmd の出力をそのまま表示する）
let diagnostics; // エラー・警告
let buildItem; // ステータスバーの「PDF」ボタン
let watchItem; // ステータスバーの「監視」ボタン

const checks = new Map(); // 文書のパス → 実行中の check
const watches = new Map(); // 文書のパス → 実行中の watch（{ process, buffer }）
const reported = new Map(); // 文書のパス → その文書の結果を表示したファイルの URI（次の結果で消す）
const shownProblems = new Set(); // 通知した「reportmd を動かせない理由」（同じ通知を何度も出さない）

function activate(context) {
  output = vscode.window.createOutputChannel('reportmd');
  diagnostics = vscode.languages.createDiagnosticCollection('reportmd');
  Preview.extensionUri = context.extensionUri;

  buildItem = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Left, 100);
  buildItem.command = 'reportmd.build';
  watchItem = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Left, 99);

  context.subscriptions.push(
    output,
    diagnostics,
    buildItem,
    watchItem,
    vscode.commands.registerCommand('reportmd.build', (uri) => withDocument(uri, build)),
    vscode.commands.registerCommand('reportmd.watch', (uri) => withDocument(uri, startWatch)),
    vscode.commands.registerCommand('reportmd.stopWatch', (uri) => withDocument(uri, (doc) => stopWatch(doc.uri.fsPath))),
    vscode.commands.registerCommand('reportmd.check', (uri) => withDocument(uri, (doc) => check(doc, true))),
    vscode.commands.registerCommand('reportmd.preview', (uri) => withDocument(uri, preview)),
    vscode.window.registerWebviewPanelSerializer(VIEW_TYPE, {
      deserializeWebviewPanel: async (panel, state) => Preview.revive(panel, state),
    }),
    vscode.commands.registerCommand('reportmd.showOutput', () => output.show(true)),
    vscode.workspace.onDidOpenTextDocument((doc) => isReport(doc) && checkOnSave() && check(doc)),
    vscode.workspace.onDidSaveTextDocument(onSave),
    vscode.workspace.onDidChangeTextDocument((e) => onChange(e.document)),
    vscode.workspace.onDidCloseTextDocument(onClose),
    vscode.window.onDidChangeActiveTextEditor(updateStatusBar),
    { dispose: () => [...watches.keys()].forEach(stopWatch) },
  );

  vscode.workspace.textDocuments.filter(isReport).forEach((doc) => checkOnSave() && check(doc));
  updateStatusBar();
}

function deactivate() {
  [...watches.keys()].forEach(stopWatch);
  checks.forEach((child) => child.kill());
}

// --- 文書 -----------------------------------------------------------------

function isReport(doc) {
  return doc.languageId === 'reportmd' && doc.uri.scheme === 'file';
}

function config() {
  return vscode.workspace.getConfiguration('reportmd');
}

function checkOnSave() {
  return config().get('checkOnSave', true);
}

// withDocument は、コマンドの対象の文書（エクスプローラーから選んだファイル、なければ開いている文書）で action を実行する。
async function withDocument(uri, action) {
  let doc;
  if (uri instanceof vscode.Uri) {
    doc = await vscode.workspace.openTextDocument(uri);
  } else {
    doc = vscode.window.activeTextEditor && vscode.window.activeTextEditor.document;
  }
  if (!doc || doc.uri.scheme !== 'file' || !/\.(reportmd|rmd)$/i.test(doc.uri.fsPath)) {
    vscode.window.showWarningMessage('reportmd の文書（.reportmd）を開いてから実行してください');
    return;
  }
  return action(doc);
}

// onSave は、保存した文書を調べ直す（終わるのを待てるように Promise を返す）。
function onSave(doc) {
  // 監視している文書は、ファイルの内容に戻す（保存した内容は、送った内容と同じなので、生成し直さない）
  if (watches.has(doc.uri.fsPath)) sendContent(doc.uri.fsPath, doc);
  if (!checkOnSave()) return;
  let targets = [];
  if (isReport(doc)) {
    targets = [doc];
  } else if (SETTING_FILES.includes(path.basename(doc.uri.fsPath))) {
    // 設定ファイルを保存したら、同じフォルダの文書を調べ直す
    const dir = path.dirname(doc.uri.fsPath);
    targets = vscode.workspace.textDocuments.filter((d) => isReport(d) && path.dirname(d.uri.fsPath) === dir);
  }
  // 監視中は watch が生成し直してエラーを表示するので、check は実行しない
  return Promise.all(targets.filter((d) => !watches.has(d.uri.fsPath)).map((d) => check(d)));
}

function onClose(doc) {
  if (!isReport(doc)) return;
  const file = doc.uri.fsPath;
  // 監視は、文書を閉じても続ける（PDF のための監視なので）。check だけ止めて、表示を消す
  if (checks.has(file)) checks.get(file).kill();
  if (!watches.has(file)) clearReported(file);
  // 保存せずに閉じたら、監視はファイルの内容で生成し直す
  if (watches.has(file)) sendContent(file, null);
}

// onChange は、監視している文書が編集されたら、少し待ってから、その内容を監視に送る
// （保存しなくても、プレビューが更新される）。
function onChange(doc) {
  const watch = watches.get(doc.uri.fsPath);
  if (!watch || !watch.live) return;
  clearTimeout(watch.timer);
  // 保存済みで、最後に送ったのも「-」なら、送り直さない。保存して保存済みに変わっただけでも、この知らせが届くので
  // （onSave が「-」を送ったあとに、もう1つ送ると、watch は保存し直したと数えてしまう。仕様 4.7）
  if (!doc.isDirty && watch.sentFile) return;
  watch.timer = setTimeout(() => sendContent(doc.uri.fsPath, doc), liveDelay());
}

// sendContent は、文書 doc の保存されていない内容を、監視（reportmd watch --stdin）に送る。
// 保存されている（または doc が null）なら、ファイルの内容を使うように知らせる。
// メッセージの形は「バイト数の行＋内容」、ファイルの内容に戻すときは「-」の行（仕様 13.4）。
function sendContent(file, doc) {
  const watch = watches.get(file);
  if (!watch || !watch.live) return;
  clearTimeout(watch.timer);
  let message = '-\n';
  if (doc && doc.isDirty) {
    const text = Buffer.from(doc.getText(), 'utf8');
    message = Buffer.concat([Buffer.from(`${text.length}\n`), text]);
  }
  if (watch.process.stdin.writable) {
    watch.process.stdin.write(message);
    watch.sentFile = message === '-\n'; // 最後に送ったのが「-」か（onChange で送り直さないため）
  }
}

// liveDelay は、入力が止まってから監視に内容を送るまでの時間（ミリ秒）。
// 生成している間に届いた内容は、reportmd が1つにまとめて、生成が終わってから生成し直す。
function liveDelay() {
  return config().get('liveUpdateDelay', 300);
}

// --- reportmd の実行 ------------------------------------------------------

// spawnReportmd は、文書のフォルダ dir で reportmd を実行する。
// 起動できれば { child, wsl, docker }（docker は Docker のイメージの中で実行したかどうか）を返す。
// 起動しなかったときは { failure }（理由。showProblem で通知する）を返す。
// 実行できる reportmd が見つからなければ、起動しない
// （名前のまま起動すると、文書のフォルダにある reportmd を起動することがあるため。lib/command.js の findInPath）。
function spawnReportmd(args, dir) {
  const env = {
    platform: process.platform,
    envPath: process.env.PATH,
    pathExt: process.env.PATHEXT,
    home: os.homedir(),
    systemRoot: process.env.SystemRoot,
    isExecutable,
  };
  const wslCommand = process.platform === 'win32' ? wslExecutable(env) : undefined;
  if (dockerEnabled()) return spawnInDocker(args, dir, env, wslCommand);
  const executable = resolveExecutable(config().get('path'), dir, env);
  if (executable === null) return { failure: 'no-reportmd' };
  const line = commandLine(executable, args, dir, process.platform, wslCommand);
  return { child: cp.spawn(line.command, line.args, { cwd: line.cwd, windowsHide: true }), wsl: line.wsl, docker: false };
}

function dockerEnabled() {
  return config().get('docker.enabled', false) === true;
}

function dockerImage() {
  return String(config().get('docker.image', 'reportmd') || '').trim() || 'reportmd';
}

// spawnInDocker は、Docker のイメージ（設定 reportmd.docker.image）の中で reportmd を実行する（lib/command.js の dockerRun）。
// ワークスペースのフォルダ（文書がワークスペースの外にあれば、文書のフォルダ）をコンテナに見せる。
// 止めるとき（child.kill）は、docker を止めるだけでなく、docker kill でコンテナも止める。
function spawnInDocker(args, dir, env, wslCommand) {
  const image = dockerImage();
  if (!validDockerImage(image)) return { failure: 'bad-image' };
  const docker = resolveDocker(dir, env);
  if (docker === null) return { failure: 'no-docker' };
  const name = `reportmd-vscode-${process.pid}-${crypto.randomBytes(6).toString('hex')}`;

  // Windows で WSL のフォルダを開いた場合は、WSL の中の docker を使い、WSL の中のパスを渡す
  const wsl = process.platform === 'win32' ? wslLocation(dir) : null;
  let root = workspaceRoot(dir);
  let dockerArgs;
  if (wsl) {
    const rootWsl = wslLocation(root);
    const base = rootWsl && rootWsl.distro.toLowerCase() === wsl.distro.toLowerCase() ? rootWsl.path : wsl.path;
    dockerArgs = dockerRun({ image, name, root: base, dir: wsl.path, platform: 'linux' }, args);
    if (dockerArgs === null) dockerArgs = dockerRun({ image, name, root: wsl.path, dir: wsl.path, platform: 'linux' }, args);
  } else {
    const user = typeof process.getuid === 'function' ? `${process.getuid()}:${process.getgid()}` : undefined;
    dockerArgs = dockerRun({ image, name, root, dir, platform: process.platform, user }, args);
    if (dockerArgs === null) {
      root = dir;
      dockerArgs = dockerRun({ image, name, root, dir, platform: process.platform, user }, args);
    }
  }
  const script = wsl ? DOCKER_WSL_SCRIPT : undefined;
  const line = commandLine(docker, dockerArgs, dir, process.platform, wslCommand, script);
  const child = cp.spawn(line.command, line.args, { cwd: line.cwd, windowsHide: true });
  const kill = child.kill.bind(child);
  child.kill = (signal) => {
    const result = kill(signal);
    const stop = commandLine(docker, ['kill', name], dir, process.platform, wslCommand);
    const stopper = cp.spawn(stop.command, stop.args, { cwd: stop.cwd, windowsHide: true, stdio: 'ignore' });
    stopper.on('error', () => {});
    return result;
  };
  return { child, wsl: line.wsl, docker: true };
}

// workspaceRoot は、フォルダ dir を含むワークスペースのフォルダのパス（なければ dir）。
function workspaceRoot(dir) {
  const folder = vscode.workspace.getWorkspaceFolder && vscode.workspace.getWorkspaceFolder(vscode.Uri.file(dir));
  return folder && folder.uri.scheme === 'file' ? folder.uri.fsPath : dir;
}

// isExecutable は、file があって、実行できるファイルかどうか（Windows では、ファイルがあるかどうか）。
function isExecutable(file) {
  try {
    if (!fs.statSync(file).isFile()) return false;
    if (process.platform !== 'win32') fs.accessSync(file, fs.constants.X_OK);
    return true;
  } catch {
    return false;
  }
}

// run は、reportmd を実行し、終わるまでの出力（標準出力と標準エラー出力をまとめたもの）を返す。
function run(args, dir, onStart) {
  return new Promise((resolve) => {
    const spawned = spawnReportmd(args, dir);
    if (spawned.failure) {
      showProblem(spawned.failure);
      resolve({ text: '', exitCode: null, wsl: false, docker: false, killed: false, failure: spawned.failure });
      return;
    }
    const { child, wsl, docker } = spawned;
    // 止めた（child.kill を呼んだ）ことを覚えておく。Docker のときは、docker run が SIGTERM をコンテナへ送り、
    // コンテナが終わってから終了コード（143 など）で終わるので、close の signal は null になる
    const kill = child.kill.bind(child);
    child.kill = (signal) => {
      child.killedByUs = true;
      return kill(signal);
    };
    if (onStart) onStart(child);
    const chunks = [];
    child.stdout.on('data', (d) => chunks.push(d));
    child.stderr.on('data', (d) => chunks.push(d));
    let failed = null;
    child.on('error', (err) => (failed = err));
    child.on('close', (code, signal) => {
      const result = {
        text: Buffer.concat(chunks).toString('utf8'),
        exitCode: code,
        errorCode: failed && failed.code,
        wsl,
        docker,
        killed: signal !== null || child.killedByUs === true,
      };
      result.failure = result.killed ? null : failureOf(result);
      if (result.failure) {
        if (docker) log(`reportmd ${args.join(' ')}（Docker）`, result.text);
        showProblem(result.failure);
      }
      // 止めた実行は、Docker で実行できたかどうかわからないので、通知を出せる状態に戻さない
      else if (docker && code !== null && !result.killed) clearDockerProblems();
      resolve(result);
    });
  });
}

// failureOf は、実行の結果から、reportmd を動かせなかった理由を返す（動かせたなら null）。
// 'no-reportmd'：reportmd が見つからない。Docker のときは lib/command.js の dockerFailure の理由。
// Docker のときは、WSL の終了コード 127 だけでは docker が見つからないとはしない（コンテナの中のコマンドの 127 もある）。
function failureOf({ errorCode, exitCode, wsl, docker, text }) {
  if (docker) return errorCode === 'ENOENT' ? 'no-docker' : dockerFailure(text || '', exitCode);
  return isNotFound({ errorCode, exitCode, wsl }) ? 'no-reportmd' : null;
}

// showProblem は、reportmd を動かせない理由を通知する（同じ理由は1回だけ）。
function showProblem(failure) {
  if (shownProblems.has(failure)) return;
  shownProblems.add(failure);
  const image = dockerImage();
  const messages = {
    'no-reportmd': ['reportmd コマンドが見つかりません。reportmd をインストール（make install）するか、設定 reportmd.path に reportmd のパスを書いてください。Docker で使う場合は、設定 reportmd.docker.enabled をオンにしてください。', 'reportmd.path'],
    'no-docker': ['docker コマンドが見つかりません。Docker をインストールするか、設定 reportmd.docker.enabled をオフにしてください。', 'reportmd.docker'],
    'bad-image': [`設定 reportmd.docker.image（${image}）は、Docker のイメージの名前として使えません。`, 'reportmd.docker.image'],
    'no-image': [`Docker のイメージ ${image} がありません。reportmd のリポジトリのフォルダで docker build -t ${image} . を実行して、イメージを作ってください。`, 'reportmd.docker.image'],
    'no-daemon': ['Docker が動いていません。Docker（Docker Desktop）を起動してください。', null],
    'no-permission': ['Docker を使う権限がありません。docker グループに入っているか確かめてください（入ったあとは、ログインし直します）。', null],
    'docker-error': ['Docker で reportmd を実行できませんでした（docker のエラーは「出力」パネルにあります）。', null],
  };
  const [text, setting] = messages[failure];
  const open = '設定を開く';
  const show = '出力を表示';
  const actions = setting ? [open] : [show];
  vscode.window.showErrorMessage(text, ...actions).then((choice) => {
    if (choice === open) vscode.commands.executeCommand('workbench.action.openSettings', setting);
    if (choice === show) output.show(true);
  });
}

// clearDockerProblems は、Docker で実行できたので、イメージがない・Docker が動いていないの通知を、また出せるようにする
// （あとで Docker を止めたときなどに、もう一度知らせる）。
function clearDockerProblems() {
  for (const failure of ['no-image', 'no-daemon', 'no-permission', 'docker-error']) shownProblems.delete(failure);
}

// log は、出力パネルに、実行したコマンドと結果を書く。
function log(title, text) {
  output.appendLine(`[${new Date().toLocaleTimeString()}] ${title}`);
  if (text.trim() !== '') output.appendLine(text.replace(/\s+$/, ''));
}

// --- エラー・警告の表示 ---------------------------------------------------

// report は、文書 file を対象にした reportmd の出力を、エラー・警告として表示する。
// 前回その文書で表示したものは消す。表示したエラーの数を返す。
function report(file, text) {
  clearReported(file);
  const dir = path.dirname(file);
  const byFile = new Map();
  let errors = 0;
  for (const d of parseDiagnostics(text)) {
    // ファイル名は、文書のフォルダからの相対パス（reportmd を文書のフォルダで実行するため）
    let target = d.file === '' ? file : path.resolve(dir, d.file.replace(/\//g, path.sep));
    if (!fs.existsSync(target)) target = file;
    for (const range of rangesFor(target, file, d)) {
      const diagnostic = new vscode.Diagnostic(
        range,
        d.message,
        d.severity === 'error' ? vscode.DiagnosticSeverity.Error : vscode.DiagnosticSeverity.Warning,
      );
      diagnostic.source = 'reportmd';
      if (!byFile.has(target)) byFile.set(target, []);
      byFile.get(target).push(diagnostic);
    }
    if (d.severity === 'error') errors++;
  }
  const uris = [];
  for (const [target, list] of byFile) {
    const uri = vscode.Uri.file(target);
    diagnostics.set(uri, list);
    uris.push(uri);
  }
  reported.set(file, uris);
  return errors;
}

function clearReported(file) {
  for (const uri of reported.get(file) || []) diagnostics.delete(uri);
  reported.delete(file);
}

// rangesFor は、エラー・警告を表示する範囲を返す。
// 行番号があればその行。なければ、メッセージの @名前 を文書の中で探し、見つからなければ先頭の行。
function rangesFor(target, file, d) {
  const text = documentText(target);
  const lines = text.split(/\r?\n/);
  const lineRange = (index) => {
    const content = lines[index] || '';
    const start = content.length - content.trimStart().length;
    return new vscode.Range(index, start, index, Math.max(content.length, start + 1));
  };
  if (d.line > 0) return [lineRange(Math.min(d.line, Math.max(lines.length, 1)) - 1)];
  if (target === file) {
    const found = referencesIn(d.message).flatMap((name) => findReferences(text, name));
    if (found.length > 0) return found.map((r) => new vscode.Range(r.line, r.start, r.line, r.end));
  } else {
    // 設定ファイルのエラーは、その項目のキーの位置
    const key = settingKeyIn(d.message);
    const found = key && findSettingKey(text, key);
    if (found) return [new vscode.Range(found.line, found.start, found.line, found.end)];
  }
  return [lineRange(0)];
}

function documentText(file) {
  const open = vscode.workspace.textDocuments.find((doc) => doc.uri.fsPath === file);
  if (open) return open.getText();
  try {
    return fs.readFileSync(file, 'utf8');
  } catch {
    return '';
  }
}

// --- check ----------------------------------------------------------------

// check は、reportmd check で誤りを調べて表示する。manual なら、結果を通知でも知らせる。
async function check(doc, manual = false) {
  const file = doc.uri.fsPath;
  if (manual && doc.isDirty) await doc.save();
  if (checks.has(file)) checks.get(file).kill(); // 前回の check が終わっていなければ止める
  let me;
  const result = await run(['check', path.basename(file)], path.dirname(file), (child) => {
    me = child;
    checks.set(file, child);
  });
  // 新しい check に置き換えられていたら、この結果は使わない
  const replaced = checks.get(file) !== me;
  if (!replaced) checks.delete(file);
  if (replaced || result.killed || result.failure) return;
  const errors = report(file, result.text);
  if (manual) {
    log(`reportmd check ${path.basename(file)}`, result.text);
    const warnings = parseDiagnostics(result.text).length - errors;
    if (errors === 0 && warnings === 0) vscode.window.showInformationMessage('問題は見つかりませんでした');
    else vscode.window.showWarningMessage(`エラー ${errors} 件・警告 ${warnings} 件（「問題」パネルに表示しています）`);
  }
}

// --- build ----------------------------------------------------------------

async function build(doc) {
  const file = doc.uri.fsPath;
  if (doc.isDirty) await doc.save();
  const args = ['build', path.basename(file)];
  // Docker の中の reportmd は、ホストの PDF ビューアを開けないので、拡張機能が開く
  const openHere = openMode() === 'external' && dockerEnabled();
  if (openMode() === 'external' && !openHere) args.push('--open');
  const pdf = pdfPath(file);

  buildItem.text = '$(sync~spin) PDF を生成中';
  Preview.setStatus(pdf, 'building', 'PDF を生成しています…');
  const result = await vscode.window.withProgress(
    { location: vscode.ProgressLocation.Window, title: 'reportmd: PDF を生成しています' },
    () => run(args, path.dirname(file)),
  );
  updateStatusBar();
  if (result.failure) return;
  log(`reportmd ${args.join(' ')}`, result.text);
  const errors = report(file, result.text);
  if (result.exitCode === 0) {
    vscode.window.setStatusBarMessage(`$(check) ${path.basename(pdf)} を出力しました`, 5000);
    if (openMode() === 'preview') Preview.show(pdf);
    if (openHere) openExternally(pdf);
  } else {
    Preview.setStatus(pdf, 'error', 'PDF を生成できませんでした（「問題」パネルを確認してください）');
    const show = '出力を表示';
    const message = errors > 0 ? `PDF を生成できませんでした（エラー ${errors} 件）` : 'PDF を生成できませんでした';
    vscode.window.showErrorMessage(message, show).then((choice) => choice === show && output.show(true));
  }
}

// openMode は、生成した PDF を開く場所（設定 reportmd.openPdf）。
// 'preview'（VS Code の中のプレビュー）・'external'（OS の PDF ビューア）・'none'
function openMode() {
  const mode = config().get('openPdf', 'preview');
  return mode === 'vscode' ? 'preview' : mode; // 'vscode' は以前の名前
}

function pdfPath(file) {
  return path.join(path.dirname(file), path.basename(file, path.extname(file)) + '.pdf');
}

// openExternally は、PDF を OS の既定のアプリ（PDF ビューア）で開く（Docker で実行したとき。reportmd の --open の代わり）。
function openExternally(pdf) {
  vscode.env.openExternal(vscode.Uri.file(pdf)).then(
    (opened) => opened || log(`${path.basename(pdf)} を開けませんでした`, ''),
    (err) => log(`${path.basename(pdf)} を開けませんでした`, String(err && err.message ? err.message : err)),
  );
}

// --- preview --------------------------------------------------------------

// preview は、PDF のプレビューを横に開き、監視を始める（入力・保存のたびに生成し直して、プレビューも更新する）。
// プレビューから始めた監視は、プレビューを閉じると止める。
async function preview(doc) {
  const file = doc.uri.fsPath;
  const panel = Preview.show(pdfPath(file));
  if (watches.has(file)) return;
  let closed = false;
  panel.onDispose.push(() => {
    closed = true;
    const watch = watches.get(file);
    if (watch && watch.fromPreview) stopWatch(file);
  });
  // 保存を待つあいだにプレビューが閉じられたら、監視を始めない（プレビューのない監視が残らないように）
  await startWatch(doc, { fromPreview: true, cancelled: () => closed });
}

// --- watch ----------------------------------------------------------------

// startWatch は、reportmd watch を起動する。fromPreview（プレビューから始めた）なら、PDF をほかで開かない。
// 設定 reportmd.liveUpdate が有効なら、--stdin を付けて、保存していない内容も送る（onChange）。
// cancelled は、保存を待つあいだに取りやめになったか（プレビューが閉じられたなど）を返す関数。
async function startWatch(doc, { fromPreview = false, live = config().get('liveUpdate', true), cancelled = () => false } = {}) {
  const file = doc.uri.fsPath;
  if (watches.has(file)) {
    vscode.window.showInformationMessage(`${path.basename(file)} は監視中です`);
    return;
  }
  // 保存した内容で生成するので、保存が終わってから監視を始める
  if (doc.isDirty && !live) {
    let saved = false;
    try {
      saved = await doc.save();
    } catch (err) {
      log(`${path.basename(file)} を保存できませんでした`, String(err && err.message ? err.message : err));
    }
    if (!saved) {
      vscode.window.showWarningMessage(`${path.basename(file)} を保存できなかったので、監視を始めません`);
      return;
    }
    // 保存を待つあいだに、取りやめになったか、ほかから監視が始まった
    if (cancelled() || watches.has(file)) return;
  }
  const args = ['watch', path.basename(file)];
  // Docker の中の reportmd は、ホストの PDF ビューアを開けないので、最初に生成できたときに拡張機能が開く
  const openHere = !fromPreview && openMode() === 'external' && dockerEnabled();
  if (!fromPreview && openMode() === 'external' && !openHere) args.push('--open');
  if (live) args.push('--stdin');
  const pdf = pdfPath(file);

  const spawned = spawnReportmd(args, path.dirname(file));
  if (spawned.failure) {
    showProblem(spawned.failure);
    Preview.setStatus(pdf, 'error', spawned.failure === 'no-reportmd' ? 'reportmd コマンドが見つかりません' : 'reportmd を Docker で実行できません');
    return;
  }
  const { child, wsl, docker } = spawned;
  const watch = { process: child, buffer: '', opened: fromPreview, openHere, wsl, docker, live, fromPreview, timer: null, sentFile: false };
  watches.set(file, watch);
  child.stdin.on('error', () => {}); // 終了したあとに書き込んでも、エラーにしない
  // 最初の生成は、送った内容（保存されていれば、ファイルの内容）で行う
  if (live) sendContent(file, doc);
  if (checks.has(file)) checks.get(file).kill();
  log(`reportmd ${args.join(' ')}`, '');
  // プレビューがあれば、出力パネルは前に出さない（プレビューに状態を表示する）
  if (!fromPreview && openMode() !== 'preview') output.show(true);
  Preview.setStatus(pdf, 'building', 'PDF を生成しています…');

  // 出力は文字列で受け取る（setEncoding）。Buffer のチャンクごとに文字列にすると、
  // チャンクの境目で割れた日本語の文字が化け、「変更を検出しました」なども見つけられなくなる
  const onData = (text) => {
    output.append(text);
    watch.buffer += text;
    // 「変更を検出しました」から先が、新しい生成の出力
    const restart = watch.buffer.lastIndexOf('変更を検出しました');
    if (restart >= 0) {
      watch.buffer = watch.buffer.slice(watch.buffer.indexOf('\n', restart) + 1);
      Preview.setStatus(pdf, 'building', 'PDF を生成しています…');
    }
    const errors = report(file, watch.buffer);
    if (/を出力しました/.test(text)) {
      if (watch.docker) clearDockerProblems();
      if (watch.openHere) {
        watch.openHere = false;
        openExternally(pdf);
      }
      if (openMode() === 'preview' && !watch.opened) {
        watch.opened = true;
        Preview.show(pdf);
      } else {
        Preview.reloadIfOpen(pdf);
      }
    } else if (errors > 0) {
      Preview.setStatus(pdf, 'error', `PDF を生成できませんでした（エラー ${errors} 件。「問題」パネルを確認してください）`);
    }
  };
  child.stdout.setEncoding('utf8');
  child.stderr.setEncoding('utf8');
  child.stdout.on('data', onData);
  child.stderr.on('data', onData);
  child.on('error', (err) => {
    if (err.code === 'ENOENT') showProblem(docker ? 'no-docker' : 'no-reportmd');
  });
  child.on('close', (code) => {
    if (watches.get(file) !== watch) return;
    watches.delete(file);
    clearTimeout(watch.timer);
    const failure = failureOf({ exitCode: code, wsl, docker, text: watch.buffer });
    if (failure) {
      showProblem(failure);
      Preview.setStatus(pdf, 'error', failure === 'no-reportmd' ? 'reportmd コマンドが見つかりません' : 'reportmd を Docker で実行できません');
    }
    // --stdin を知らない古い reportmd なら、保存したときだけ生成し直す監視で始め直す
    if (live && /不明なオプションです: --stdin/.test(watch.buffer)) {
      vscode.window.showWarningMessage(
        'この reportmd は、保存していない内容のプレビューに対応していません。reportmd を更新してください（make install）。それまでは、保存したときに更新します。',
      );
      startWatch(doc, { fromPreview, live: false });
      return;
    }
    output.appendLine(`[${new Date().toLocaleTimeString()}] ${path.basename(file)} の監視を終了しました`);
    updateStatusBar();
  });
  updateStatusBar();
}

function stopWatch(file) {
  const watch = watches.get(file);
  if (!watch) return;
  watches.delete(file);
  clearTimeout(watch.timer);
  watch.process.kill();
  output.appendLine(`[${new Date().toLocaleTimeString()}] ${path.basename(file)} の監視を終了しました`);
  updateStatusBar();
}

// --- ステータスバー -------------------------------------------------------

function updateStatusBar() {
  const editor = vscode.window.activeTextEditor;
  const doc = editor && editor.document;
  const watching = !!doc && watches.has(doc.uri.fsPath);
  vscode.commands.executeCommand('setContext', 'reportmd.watching', watching);
  if (!doc || !isReport(doc)) {
    buildItem.hide();
    watchItem.hide();
    return;
  }
  buildItem.text = '$(file-pdf) PDF';
  buildItem.tooltip = 'PDF を生成する（reportmd build）';
  buildItem.show();
  if (watching) {
    watchItem.text = '$(eye) 監視中';
    watchItem.tooltip = '変更のたびに PDF を生成し直しています。クリックで監視を止める';
    watchItem.command = 'reportmd.stopWatch';
  } else {
    watchItem.text = '$(eye-closed) 監視';
    watchItem.tooltip = '変更のたびに PDF を生成し直す（reportmd watch）';
    watchItem.command = 'reportmd.watch';
  }
  watchItem.show();
}

// _test は、テストから監視の状態を調べるためのもの
module.exports = { activate, deactivate, _test: { watches } };
