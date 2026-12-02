// reportmd を実行するコマンドラインの組み立てのテスト。
const test = require('node:test');
const assert = require('node:assert');
const cp = require('node:child_process');
const {
  wslLocation,
  commandLine,
  findInPath,
  resolveExecutable,
  wslExecutable,
  isNotFound,
  validDockerImage,
  containerPath,
  mountOption,
  dockerRun,
  resolveDocker,
  dockerFailure,
  DOCKER_WSL_SCRIPT,
} = require('../lib/command');

test('WSL のフォルダを指す Windows のパス', () => {
  assert.deepStrictEqual(wslLocation('\\\\wsl.localhost\\Ubuntu\\home\\sou\\レポート'), { distro: 'Ubuntu', path: '/home/sou/レポート' });
  assert.deepStrictEqual(wslLocation('\\\\wsl$\\Ubuntu-22.04\\tmp\\'), { distro: 'Ubuntu-22.04', path: '/tmp' });
  assert.deepStrictEqual(wslLocation('\\\\WSL.LOCALHOST\\Ubuntu'), { distro: 'Ubuntu', path: '/' });
  assert.strictEqual(wslLocation('C:\\Users\\sou'), null);
  assert.strictEqual(wslLocation('/home/sou'), null);
  assert.strictEqual(wslLocation('\\\\server\\share\\x'), null);
});

test('Windows で WSL のフォルダを開いた場合は、wsl.exe を通して実行する', () => {
  const line = commandLine('reportmd', ['check', 'a b.reportmd'], '\\\\wsl.localhost\\Ubuntu\\home\\sou\\r', 'win32');
  assert.deepStrictEqual(line, {
    command: 'wsl.exe',
    args: ['-d', 'Ubuntu', '--cd', '/home/sou/r', '-e', 'bash', '-lc', 'exec "$0" "$@"', 'reportmd', 'check', 'a b.reportmd'],
    cwd: undefined,
    wsl: true,
  });
});

test('それ以外は、文書のフォルダでそのまま実行する', () => {
  assert.deepStrictEqual(commandLine('reportmd', ['build', 'a.reportmd'], '/home/sou/r', 'linux'), {
    command: 'reportmd',
    args: ['build', 'a.reportmd'],
    cwd: '/home/sou/r',
    wsl: false,
  });
  assert.deepStrictEqual(commandLine('C:\\bin\\reportmd.exe', ['build', 'a.reportmd'], 'C:\\r', 'win32').command, 'C:\\bin\\reportmd.exe');
});

test('WSL のフォルダでは、指定した wsl.exe のパスで起動する', () => {
  const line = commandLine('reportmd', ['check', 'a.reportmd'], '\\\\wsl$\\Ubuntu\\r', 'win32', 'C:\\Windows\\System32\\wsl.exe');
  assert.strictEqual(line.command, 'C:\\Windows\\System32\\wsl.exe');
});

// files にあるファイルだけが「ある」環境（Windows の名前は、大文字・小文字を区別しない）
const env = (files, envPath, platform = 'linux', extra = {}) => ({
  platform,
  envPath,
  home: '/home/sou',
  isExecutable: (file) => files.some((f) => (platform === 'win32' ? f.toLowerCase() === file.toLowerCase() : f === file)),
  ...extra,
});

test('Linux・macOS で実行する reportmd を決める', () => {
  const linux = (files, envPath = '/usr/bin:/bin') => env(files, envPath);
  // 設定がパスなら、それを使う
  assert.strictEqual(resolveExecutable('/opt/reportmd', '/home/sou/r', linux([])), '/opt/reportmd');
  assert.strictEqual(resolveExecutable(' /opt/reportmd ', '/home/sou/r', linux([])), '/opt/reportmd');
  // PATH にあれば、その絶対パス（~/.local/bin より PATH が先）
  assert.strictEqual(resolveExecutable('', '/home/sou/r', linux(['/bin/reportmd', '/home/sou/.local/bin/reportmd'])), '/bin/reportmd');
  // PATH になく、~/.local/bin にあれば、そちら
  assert.strictEqual(resolveExecutable(undefined, '/home/sou/r', linux(['/home/sou/.local/bin/reportmd'])), '/home/sou/.local/bin/reportmd');
  // どちらにもなければ null（起動しない）
  assert.strictEqual(resolveExecutable('', '/home/sou/r', linux([])), null);
  // 設定が名前だけなら、PATH から探す（~/.local/bin は使わない）
  assert.strictEqual(resolveExecutable('reportmd2', '/home/sou/r', linux(['/usr/bin/reportmd2'])), '/usr/bin/reportmd2');
  assert.strictEqual(resolveExecutable('reportmd2', '/home/sou/r', linux(['/home/sou/.local/bin/reportmd2'])), null);
});

test('Linux・macOS で、文書のフォルダ（PATH の空の項目・相対パス）からは探さない', () => {
  const files = ['/home/sou/r/reportmd', '/home/sou/r/bin/reportmd'];
  for (const envPath of [':/usr/bin', '/usr/bin:', '/usr/bin::/bin', '.:/usr/bin', 'bin:/usr/bin', '']) {
    assert.strictEqual(resolveExecutable('', '/home/sou/r', env(files, envPath)), null, `PATH=${envPath}`);
  }
});

test('Windows で実行する reportmd を決める', () => {
  const win = (files, envPath = 'C:\\Windows\\System32;C:\\Tools', pathExt = '.COM;.EXE;.BAT;.CMD') => env(files, envPath, 'win32', { pathExt });
  // PATH にあれば、その絶対パス
  assert.strictEqual(resolveExecutable('', 'C:\\r', win(['C:\\Tools\\reportmd.exe'])), 'C:\\Tools\\reportmd.exe');
  // 引用符で囲まれた PATH の項目
  assert.strictEqual(
    resolveExecutable('', 'C:\\r', win(['C:\\Program Files\\reportmd\\reportmd.exe'], '"C:\\Program Files\\reportmd";C:\\Tools')),
    'C:\\Program Files\\reportmd\\reportmd.exe',
  );
  // PATHEXT の順（.COM が .EXE より先）。.bat・.cmd は spawn で直接起動できないので使わない
  assert.strictEqual(resolveExecutable('', 'C:\\r', win(['C:\\Tools\\reportmd.exe', 'C:\\Tools\\reportmd.com'])), 'C:\\Tools\\reportmd.com');
  assert.strictEqual(resolveExecutable('', 'C:\\r', win(['C:\\Tools\\reportmd.cmd', 'C:\\Tools\\reportmd.bat'])), null);
  // PATHEXT がなければ既定の値
  assert.strictEqual(resolveExecutable('', 'C:\\r', win(['C:\\Tools\\reportmd.exe'], 'C:\\Tools', undefined)), 'C:\\Tools\\reportmd.exe');
  // 設定が名前だけなら PATH から探す。拡張子まで書いてあれば、そのままの名前も探す
  assert.strictEqual(resolveExecutable('reportmd.exe', 'C:\\r', win(['C:\\Tools\\reportmd.exe'])), 'C:\\Tools\\reportmd.exe');
  // 設定がパスなら、それを使う
  assert.strictEqual(resolveExecutable('D:\\bin\\reportmd.exe', 'C:\\r', win([])), 'D:\\bin\\reportmd.exe');
  // ~/.local/bin は使わない。どこにもなければ null（起動しない）
  assert.strictEqual(resolveExecutable('', 'C:\\r', win(['/home/sou/.local/bin/reportmd'])), null);
});

test('Windows で、文書のフォルダにある reportmd.exe は起動しない', () => {
  // リポジトリに置かれた reportmd.exe（PATH の reportmd はない）
  const planted = ['C:\\repo\\reportmd.exe', 'C:\\repo\\reportmd.com', 'C:\\repo\\bin\\reportmd.exe'];
  for (const envPath of ['C:\\Windows\\System32', 'C:\\Windows\\System32;', ';C:\\Windows\\System32', '.;C:\\Windows', 'bin;C:\\Windows', '\\repo;C:\\Windows', 'C:repo', '']) {
    assert.strictEqual(resolveExecutable('', 'C:\\repo', env(planted, envPath, 'win32')), null, `PATH=${envPath}`);
  }
  // PATH にもあるときは、PATH のもの
  assert.strictEqual(
    resolveExecutable('', 'C:\\repo', env([...planted, 'C:\\Tools\\reportmd.exe'], '.;C:\\Tools', 'win32')),
    'C:\\Tools\\reportmd.exe',
  );
  // UNC の PATH の項目は使う
  assert.strictEqual(resolveExecutable('', 'C:\\repo', env(['\\\\server\\tools\\reportmd.exe'], '\\\\server\\tools', 'win32')), '\\\\server\\tools\\reportmd.exe');
});

test('Windows で WSL のフォルダを開いた場合は、Windows の PATH から探さない', () => {
  const win = env([], 'C:\\Windows\\System32', 'win32');
  assert.strictEqual(resolveExecutable('', '\\\\wsl.localhost\\Ubuntu\\home\\sou\\r', win), 'reportmd');
  assert.strictEqual(resolveExecutable('/home/sou/.local/bin/reportmd', '\\\\wsl.localhost\\Ubuntu\\home\\sou\\r', win), '/home/sou/.local/bin/reportmd');
});

test('名前を PATH から探す', () => {
  assert.strictEqual(findInPath('reportmd', env(['/a/reportmd', '/b/reportmd'], '/a:/b')), '/a/reportmd');
  assert.strictEqual(findInPath('reportmd', env([], '/a:/b')), null);
  assert.strictEqual(findInPath('reportmd', env(['/a/reportmd'], undefined)), null);
});

test('wsl.exe の場所', () => {
  // PATH にあれば、その絶対パス
  assert.strictEqual(wslExecutable(env(['C:\\Windows\\System32\\wsl.exe'], 'C:\\Windows\\System32', 'win32')), 'C:\\Windows\\System32\\wsl.exe');
  // 文書のフォルダの wsl.exe は使わず、SystemRoot の System32 のもの
  assert.strictEqual(wslExecutable(env(['C:\\repo\\wsl.exe'], '.', 'win32', { systemRoot: 'D:\\Win' })), 'D:\\Win\\System32\\wsl.exe');
  assert.strictEqual(wslExecutable(env([], '', 'win32')), 'C:\\Windows\\System32\\wsl.exe');
});

test('reportmd が見つからないこと', () => {
  assert.ok(isNotFound({ errorCode: 'ENOENT', exitCode: null, wsl: false }));
  assert.ok(isNotFound({ exitCode: 127, wsl: true }));
  assert.ok(!isNotFound({ exitCode: 127, wsl: false }));
  assert.ok(!isNotFound({ exitCode: 1, wsl: true }));
});

// --- Docker ---------------------------------------------------------------

test('Docker のイメージの名前', () => {
  for (const ok of ['reportmd', 'reportmd:latest', 'ghcr.io/sou/reportmd:0.23.0', 'reportmd@sha256:0123abcd', 'my_reportmd.v2']) {
    assert.strictEqual(validDockerImage(ok), true, ok);
  }
  // オプションと取り違えるもの・空白を含むもの
  for (const ng of ['', '-v', '--privileged', 'report md', ':latest']) assert.strictEqual(validDockerImage(ng), false, ng);
});

test('コンテナの中の作業フォルダ', () => {
  assert.strictEqual(containerPath('/home/sou/ws', '/home/sou/ws', 'linux'), '/work');
  assert.strictEqual(containerPath('/home/sou/ws', '/home/sou/ws/レポート/第1回', 'linux'), '/work/レポート/第1回');
  assert.strictEqual(containerPath('C:\\Users\\sou\\ws', 'C:\\Users\\sou\\ws\\r', 'win32'), '/work/r');
  assert.strictEqual(containerPath('C:\\Users\\sou\\ws', 'c:\\users\\sou\\WS\\r', 'win32'), '/work/r');
  // root の外
  assert.strictEqual(containerPath('/home/sou/ws', '/home/sou/other', 'linux'), null);
  assert.strictEqual(containerPath('/home/sou/ws', '/home/sou/ws2', 'linux'), null);
  assert.strictEqual(containerPath('C:\\ws', 'D:\\ws', 'win32'), null);
  // 「..」で始まる名前のフォルダは、root の中
  assert.strictEqual(containerPath('/home/sou/ws', '/home/sou/ws/..a', 'linux'), '/work/..a');
});

test('--mount の値（, と " を含むパスは囲む）', () => {
  assert.strictEqual(mountOption('/home/sou/ws', '/work'), 'type=bind,source=/home/sou/ws,target=/work');
  assert.strictEqual(mountOption('C:\\Users\\sou\\my ws', '/work'), 'type=bind,source=C:\\Users\\sou\\my ws,target=/work');
  assert.strictEqual(mountOption('/home/sou/a,b"c', '/work'), 'type=bind,"source=/home/sou/a,b""c",target=/work');
});

test('docker run の引数', () => {
  const options = { image: 'reportmd', name: 'reportmd-vscode-1-ab', root: '/home/sou/ws', dir: '/home/sou/ws/r', platform: 'linux', user: '1000:1000' };
  assert.deepStrictEqual(dockerRun(options, ['watch', 'a b.reportmd', '--stdin']), [
    'run', '--rm', '-i', '--init', '--pull', 'never', '--name', 'reportmd-vscode-1-ab',
    '--mount', 'type=bind,source=/home/sou/ws,target=/work', '-w', '/work/r', '--user', '1000:1000',
    'reportmd', 'watch', 'a b.reportmd', '--stdin',
  ]);
  // Windows では --user を付けない
  const win = dockerRun({ ...options, root: 'C:\\ws', dir: 'C:\\ws', platform: 'win32', user: undefined }, ['check', 'a.reportmd']);
  assert.ok(!win.includes('--user'));
  assert.deepStrictEqual(win.slice(win.indexOf('--mount'), win.indexOf('--mount') + 4), ['--mount', 'type=bind,source=C:\\ws,target=/work', '-w', '/work']);
  // 文書のフォルダが root の外なら null
  assert.strictEqual(dockerRun({ ...options, dir: '/tmp' }, ['check', 'a.reportmd']), null);
});

test('Windows で WSL のフォルダを開いた場合は、WSL の中の docker に、WSL の利用者の --user を付けて実行する', () => {
  const args = dockerRun({ image: 'reportmd', name: 'n', root: '/home/sou/ws', dir: '/home/sou/ws', platform: 'linux' }, ['check', 'a.reportmd']);
  const line = commandLine('docker', args, '\\\\wsl.localhost\\Ubuntu\\home\\sou\\ws', 'win32', 'wsl.exe', DOCKER_WSL_SCRIPT);
  assert.deepStrictEqual(line.args.slice(0, 9), ['-d', 'Ubuntu', '--cd', '/home/sou/ws', '-e', 'bash', '-lc', DOCKER_WSL_SCRIPT, 'docker']);
  // スクリプトを bash で動かすと、run の直後に --user が入る
  const result = cp.spawnSync('bash', ['-c', DOCKER_WSL_SCRIPT.replace(/^exec "\$0"/, 'printf "%s\\n"'), 'docker', ...args], { encoding: 'utf8' });
  if (result.error) return; // bash がない環境（Windows）では、組み立てだけを確かめる
  const id = (flag) => cp.spawnSync('id', [flag], { encoding: 'utf8' }).stdout.trim();
  assert.deepStrictEqual(result.stdout.trim().split('\n'), ['run', '--user', `${id('-u')}:${id('-g')}`, ...args.slice(1)]);
});

test('docker を探す', () => {
  const linux = (files, envPath = '/usr/bin:/bin') => env(files, envPath);
  assert.strictEqual(resolveDocker('/home/sou/r', linux(['/usr/bin/docker'])), '/usr/bin/docker');
  assert.strictEqual(resolveDocker('/home/sou/r', linux([])), null);
  // 文書のフォルダの docker は使わない
  assert.strictEqual(resolveDocker('/home/sou/r', linux(['/home/sou/r/docker'], ':/usr/bin')), null);
  // macOS で、PATH になければ Docker Desktop の場所
  const mac = env(['/Applications/Docker.app/Contents/Resources/bin/docker'], '/usr/bin:/bin', 'darwin');
  assert.strictEqual(resolveDocker('/Users/sou/r', mac), '/Applications/Docker.app/Contents/Resources/bin/docker');
  assert.strictEqual(resolveDocker('/Users/sou/r', env(['/Users/sou/.docker/bin/docker'], '/usr/bin', 'darwin', { home: '/Users/sou' })), '/Users/sou/.docker/bin/docker');
  // Linux では、PATH の外を探さない
  assert.strictEqual(resolveDocker('/home/sou/r', linux(['/usr/local/bin/docker'])), null);
  // Windows
  const win = env(['C:\\Program Files\\Docker\\Docker\\resources\\bin\\docker.exe'], 'C:\\Windows;C:\\Program Files\\Docker\\Docker\\resources\\bin', 'win32');
  assert.strictEqual(resolveDocker('C:\\r', win), 'C:\\Program Files\\Docker\\Docker\\resources\\bin\\docker.exe');
  // Windows で WSL のフォルダなら、WSL の中の docker
  assert.strictEqual(resolveDocker('\\\\wsl$\\Ubuntu\\r', env([], '', 'win32')), 'docker');
});

test('Docker で reportmd を動かせなかったこと', () => {
  assert.strictEqual(dockerFailure('Unable to find image \'reportmd:latest\' locally\ndocker: Error response from daemon: No such image: reportmd:latest', 125), 'no-image');
  assert.strictEqual(dockerFailure('failed to connect to the docker API at unix:///var/run/docker.sock; check if the path is correct and if the daemon is running', 1), 'no-daemon');
  assert.strictEqual(dockerFailure('docker: Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?', 125), 'no-daemon');
  assert.strictEqual(dockerFailure('error during connect: this error may indicate that the docker daemon is not running', 1), 'no-daemon');
  // reportmd 自身のエラー（文書に「No such image」と書いてあっても、終了コードが 125 でなければ違う）
  assert.strictEqual(dockerFailure('a.reportmd:3: error: No such image: fig.png', 1), null);
  // reportmd の出力に、Docker が動いていない・権限がないときの文言があっても、docker 自身のエラーでなければ違う
  assert.strictEqual(dockerFailure('a.reportmd:3: error: Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?', 1), null);
  assert.strictEqual(dockerFailure('a.reportmd:3: warning: 引用\nCannot connect to the Docker daemon at unix:///var/run/docker.sock.', 1), null);
  assert.strictEqual(dockerFailure('a.reportmd:5: error: permission denied while trying to connect to the docker API', 1), null);
  assert.strictEqual(dockerFailure('a.reportmd:5: error: error during connect', 1), null);
  assert.strictEqual(dockerFailure('a.pdf を出力しました', 0), null);
  assert.strictEqual(dockerFailure('', null), null);
  // docker のエラーより前の、wsl.exe や docker の警告と空行は飛ばす
  assert.strictEqual(dockerFailure('wsl: localhost のプロキシの設定が検出されましたが、WSL にミラーリングされていません。\nCannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?', 1), 'no-daemon');
  assert.strictEqual(dockerFailure('\r\nWARNING: Error loading config file: /home/sou/.docker/config.json: permission denied\r\npermission denied while trying to connect to the docker API at unix:///var/run/docker.sock', 1), 'no-permission');
  assert.strictEqual(dockerFailure('wsl: 警告\nWARNING: Error loading config file: x\n\ndocker: error during connect: Head "http://%2F%2F.%2Fpipe%2Fdocker_engine/_ping": open //./pipe/docker_engine', 1), 'no-daemon');
  // 飛ばすのは警告だけで、reportmd の出力のあとの文言は、これまでどおり Docker の問題としない
  assert.strictEqual(dockerFailure('WARNING: x\na.reportmd:3: error: 引用\nCannot connect to the Docker daemon at unix:///var/run/docker.sock.', 1), null);
  // 権限がない（Linux で docker グループに入っていない）
  assert.strictEqual(dockerFailure('permission denied while trying to connect to the docker API at unix:///var/run/docker.sock', 1), 'no-permission');
  assert.strictEqual(dockerFailure('docker: permission denied while trying to connect to the Docker daemon socket at unix:///var/run/docker.sock', 126), 'no-permission');
  // そのほかの docker run の失敗（終了コード 125）
  assert.strictEqual(dockerFailure('docker: invalid reference format: repository name must be lowercase.', 125), 'docker-error');
  assert.strictEqual(dockerFailure('unknown flag: --pull', 125), 'docker-error');
  // WSL の中に docker がない
  assert.strictEqual(dockerFailure('bash: line 1: exec: docker: not found', 127), 'no-docker');
  assert.strictEqual(dockerFailure("The command 'docker' could not be found in this WSL 2 distro.\nWe recommend to activate the WSL integration in Docker Desktop settings.", 1), 'no-docker');
  // コンテナの中のコマンドの 127 は、docker が見つからないこととは違う
  assert.strictEqual(dockerFailure('exec: "reportmd": executable file not found in $PATH', 127), null);
});
