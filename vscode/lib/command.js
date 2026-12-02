// reportmd を実行するためのコマンドラインを組み立てる。VS Code に依存しない部分。
'use strict';

const path = require('node:path');

// Windows の VS Code で WSL のフォルダ（\\wsl.localhost\Ubuntu\home\... や \\wsl$\Ubuntu\...）を
// 直接開いた場合のパス
const wslUNC = /^\\\\(?:wsl\.localhost|wsl\$)\\([^\\]+)((?:\\.*)?)$/i;

/**
 * wslLocation は、WSL のフォルダを指す Windows のパスを、ディストリビューション名と Linux のパスにする。
 * WSL のパスでなければ null。
 * @param {string} windowsPath
 * @returns {{distro: string, path: string} | null}
 */
function wslLocation(windowsPath) {
  const m = wslUNC.exec(windowsPath);
  if (!m) return null;
  const rest = m[2].replace(/\\/g, '/').replace(/\/+$/, '');
  return { distro: m[1], path: rest === '' ? '/' : rest };
}

/**
 * commandLine は、ディレクトリ dir で「reportmd args...」を実行するためのコマンドラインを返す。
 *   - Linux・macOS（WSL に接続した VS Code を含む）: そのまま実行する
 *   - Windows で WSL のフォルダを開いた場合: wsl.exe を通して、WSL の中の reportmd を実行する。
 *     ログインシェル（bash -l）を使うのは、~/.local/bin を PATH に入れる ~/.profile を読むため
 *   - Windows のそのほかのフォルダ: Windows の reportmd（reportmd.exe）を実行する
 * @param {string} executable reportmd のパス（resolveExecutable で決めたもの）
 * @param {string[]} args
 * @param {string} dir
 * @param {string} platform process.platform
 * @param {string} [wslCommand] wsl.exe のパス（wslExecutable で決めたもの）
 * @param {string} [wslScript] WSL のフォルダの場合に、bash -lc に渡すスクリプト（$0 が executable、$@ が args）
 * @returns {{command: string, args: string[], cwd: string | undefined, wsl: boolean}}
 */
function commandLine(executable, args, dir, platform, wslCommand = 'wsl.exe', wslScript = 'exec "$0" "$@"') {
  if (platform === 'win32') {
    const wsl = wslLocation(dir);
    if (wsl) {
      return {
        command: wslCommand,
        args: ['-d', wsl.distro, '--cd', wsl.path, '-e', 'bash', '-lc', wslScript, executable, ...args],
        cwd: undefined,
        wsl: true,
      };
    }
  }
  return { command: executable, args, cwd: dir, wsl: false };
}

// spawn が（シェルを通さずに）直接起動できる拡張子。.bat・.cmd は cmd.exe を通さないと起動できない
const windowsDirectExtensions = ['.exe', '.com'];
const windowsDefaultPathExt = '.COM;.EXE;.BAT;.CMD';

/**
 * @typedef {object} LookupEnv
 * @property {string} platform process.platform
 * @property {string | undefined} envPath 環境変数 PATH
 * @property {string | undefined} [pathExt] 環境変数 PATHEXT（Windows のみ）
 * @property {string} [home] ホームディレクトリ
 * @property {(file: string) => boolean} isExecutable そのファイルがあって、実行できるか
 */

/**
 * hasDirectory は、コマンドの指定がフォルダを含む（名前だけではない）かどうか。
 * @param {string} command
 * @param {string} platform
 * @returns {boolean}
 */
function hasDirectory(command, platform) {
  return platform === 'win32' ? /[\\/]|^[a-zA-Z]:/.test(command) : command.includes('/');
}

/**
 * isAbsoluteDir は、PATH の項目が絶対パスかどうか。
 * Windows では、ドライブ名から始まるもの（C:\...）と UNC（\\server\share\...）だけを絶対パスとする
 * （\bin のような「今のドライブ」からのパスや、C:bin のような「そのドライブの今のフォルダ」からのパスは使わない）。
 * @param {string} dir
 * @param {string} platform
 * @returns {boolean}
 */
function isAbsoluteDir(dir, platform) {
  return platform === 'win32' ? /^(?:[a-zA-Z]:[\\/]|[\\/]{2}[^\\/])/.test(dir) : dir.startsWith('/');
}

/**
 * findInPath は、コマンドの名前 name を、環境変数 PATH の絶対パスのフォルダだけから探し、見つかったファイルの絶対パスを返す。
 * 見つからなければ null。
 * 名前だけを spawn に渡すと、Windows（libuv）は PATH より先に作業フォルダ（spawn の cwd。ここでは文書のフォルダ）を探し、
 * Linux・macOS も PATH の空の項目や「.」を作業フォルダとして探す。文書のフォルダに置かれた reportmd を起動しないよう、
 * 作業フォルダを指す項目（空・相対パス）は使わない。
 * Windows では、PATHEXT の順に拡張子を付けて探す（spawn が直接起動できる .exe・.com だけ）。
 * @param {string} name
 * @param {LookupEnv} env
 * @returns {string | null}
 */
function findInPath(name, env) {
  const win = env.platform === 'win32';
  const p = win ? path.win32 : path.posix;
  let names = [name];
  if (win) {
    const exts = (env.pathExt || windowsDefaultPathExt)
      .split(';')
      .map((ext) => ext.trim().toLowerCase())
      .filter((ext) => windowsDirectExtensions.includes(ext));
    // 拡張子まで書いてあれば、まずそのまま探す（Windows のコマンドの探し方と同じ）
    names = windowsDirectExtensions.includes(path.win32.extname(name).toLowerCase()) ? [name] : [];
    names.push(...exts.map((ext) => name + ext));
  }
  for (const item of (env.envPath || '').split(p.delimiter)) {
    // Windows の PATH の項目は、"C:\Program Files\x" のように引用符で囲まれていることがある
    const dir = win ? item.trim().replace(/^"(.*)"$/, '$1') : item;
    if (!isAbsoluteDir(dir, env.platform)) continue;
    for (const n of names) {
      const file = p.join(dir, n);
      if (env.isExecutable(file)) return file;
    }
  }
  return null;
}

/**
 * resolveExecutable は、ディレクトリ dir の文書に対して実行する reportmd を決める。
 * 実行できる reportmd が見つからなければ null（起動せずに、見つからないことを知らせる）。
 *   - Windows で WSL のフォルダを開いた場合: 設定 reportmd.path（なければ「reportmd」）を、そのまま WSL に渡す。
 *     WSL の中のログインシェルが、WSL の PATH から探す
 *   - 設定 reportmd.path がフォルダを含むパスなら、それを使う
 *   - 設定が名前だけ（または空で「reportmd」）なら、PATH から探して絶対パスにする（findInPath）。
 *     名前のまま spawn に渡すと、文書のフォルダにある同じ名前のファイルを起動することがあるため
 *   - 設定が空で、Linux・macOS の PATH に見つからず、make install の既定の場所（~/.local/bin/reportmd）にあれば、
 *     そちらを使う。VS Code は、ログインシェルの PATH を引き継がずに起動されることがあるため
 * @param {string | undefined} configured 設定 reportmd.path
 * @param {string} dir 文書のフォルダ
 * @param {LookupEnv} env
 * @returns {string | null}
 */
function resolveExecutable(configured, dir, env) {
  const setting = (configured || '').trim();
  if (env.platform === 'win32' && wslLocation(dir)) return setting || 'reportmd';
  if (setting !== '' && hasDirectory(setting, env.platform)) return setting;
  const found = findInPath(setting || 'reportmd', env);
  if (found) return found;
  if (setting === '' && env.platform !== 'win32' && env.home) {
    const fallback = path.posix.join(env.home, '.local', 'bin', 'reportmd');
    if (env.isExecutable(fallback)) return fallback;
  }
  return null;
}

/**
 * wslExecutable は、Windows で WSL のフォルダの reportmd を実行するときに使う wsl.exe の絶対パスを返す。
 * PATH から探し、なければ Windows のフォルダ（環境変数 SystemRoot）の System32 の wsl.exe とする。
 * @param {LookupEnv & {systemRoot?: string}} env
 * @returns {string}
 */
function wslExecutable(env) {
  return findInPath('wsl', { ...env, platform: 'win32' }) || path.win32.join(env.systemRoot || 'C:\\Windows', 'System32', 'wsl.exe');
}

// --- Docker ---------------------------------------------------------------

// コンテナの中で、レポートのフォルダ（ワークスペースのフォルダ）を見せる場所
const DOCKER_WORKDIR = '/work';

// Docker のイメージの名前・タグ・ダイジェストに使える文字（オプションと取り違えないよう、- では始まらないこと）
const dockerImagePattern = /^[a-zA-Z0-9][a-zA-Z0-9._\/:@-]*$/;

/**
 * validDockerImage は、設定 reportmd.docker.image がイメージの名前として使えるかどうか。
 * @param {string} image
 * @returns {boolean}
 */
function validDockerImage(image) {
  return dockerImagePattern.test(image);
}

/**
 * containerPath は、ホストのフォルダ dir を、root をコンテナの /work に見せたときのコンテナの中のパスにする。
 * dir が root の中になければ null。
 * @param {string} root コンテナに見せるフォルダ（ホストのパス）
 * @param {string} dir 文書のフォルダ（ホストのパス）
 * @param {string} platform process.platform
 * @returns {string | null}
 */
function containerPath(root, dir, platform) {
  const p = platform === 'win32' ? path.win32 : path.posix;
  const rel = p.relative(root, dir);
  if (rel === '') return DOCKER_WORKDIR;
  if (rel === '..' || rel.startsWith('..' + p.sep) || p.isAbsolute(rel)) return null;
  return path.posix.join(DOCKER_WORKDIR, ...rel.split(p.sep));
}

/**
 * mountOption は、ホストのフォルダ source をコンテナの target に見せる --mount の値を返す。
 * 値は CSV として読まれるので、, と " を含むパスは " で囲む（-v は、: を含むパスを正しく扱えない）。
 * @param {string} source
 * @param {string} target
 * @returns {string}
 */
function mountOption(source, target) {
  const field = (text) => (/[,"]/.test(text) ? `"${text.replace(/"/g, '""')}"` : text);
  return ['type=bind', field(`source=${source}`), field(`target=${target}`)].join(',');
}

/**
 * dockerRun は、Docker のイメージの中の reportmd を「reportmd args...」として実行するための、docker の引数を返す。
 *   - root（ワークスペースのフォルダ。なければ文書のフォルダ）をコンテナの /work に見せ、文書のフォルダに当たる場所で実行する。
 *     文書のフォルダだけでなくワークスペースのフォルダを見せるのは、../ で上のフォルダの図や文献を使えるようにするため
 *   - -i：監視（watch --stdin）で、保存していない内容を標準入力から送るため
 *   - --init：reportmd はコンテナの中で PID 1 になり、そのままでは止めるシグナルを受け取れないため
 *   - --pull never：イメージがないときに、Docker Hub から同じ名前のイメージを取ってこないようにする
 *   - --name：止めるときに docker kill で確実に止めるため（Windows では docker を止めても、コンテナが残ることがある）
 *   - user：できた PDF を自分の持ち物にするための --user の値（"1000:1000"）。Windows では付けない
 * Windows で WSL のフォルダを開いた場合は、root・dir を WSL の中のパスにしてから渡す（docker は WSL の中で動かす）。
 * dir が root の中になければ null。
 * @param {{image: string, name: string, root: string, dir: string, platform: string, user?: string}} options
 * @param {string[]} args reportmd の引数
 * @returns {string[] | null}
 */
function dockerRun({ image, name, root, dir, platform, user }, args) {
  const workdir = containerPath(root, dir, platform);
  if (workdir === null) return null;
  const run = ['run', '--rm', '-i', '--init', '--pull', 'never', '--name', name, '--mount', mountOption(root, DOCKER_WORKDIR), '-w', workdir];
  if (user) run.push('--user', user);
  return [...run, image, ...args];
}

// WSL のフォルダの場合に bash -lc に渡すスクリプト。docker run の直後に、WSL の利用者の --user を加える
// （$0 が docker、$1 が run。Windows の側からは、WSL の利用者の番号がわからないため）
const DOCKER_WSL_SCRIPT = 'exec "$0" "$1" --user "$(id -u):$(id -g)" "${@:2}"';

// macOS で、VS Code が PATH を引き継がずに起動されたときに探す docker の場所（Docker Desktop・Homebrew）
const macDockerPlaces = (home) => [
  '/usr/local/bin/docker',
  '/opt/homebrew/bin/docker',
  ...(home ? [path.posix.join(home, '.docker', 'bin', 'docker')] : []),
  '/Applications/Docker.app/Contents/Resources/bin/docker',
];

/**
 * resolveDocker は、ディレクトリ dir の文書に対して実行する docker を決める。見つからなければ null。
 *   - Windows で WSL のフォルダを開いた場合: 「docker」を WSL に渡す（WSL の中のログインシェルが、WSL の PATH から探す）
 *   - そのほか: PATH の絶対パスのフォルダから探す（findInPath。文書のフォルダにある docker は使わない）。
 *     macOS で PATH に見つからなければ、Docker Desktop・Homebrew の場所を探す
 * @param {string} dir
 * @param {LookupEnv} env
 * @returns {string | null}
 */
function resolveDocker(dir, env) {
  if (env.platform === 'win32' && wslLocation(dir)) return 'docker';
  const found = findInPath('docker', env);
  if (found) return found;
  if (env.platform === 'darwin') return macDockerPlaces(env.home).find((file) => env.isExecutable(file)) || null;
  return null;
}

/**
 * dockerFailure は、docker で実行した結果が、reportmd を動かせなかったことを表しているかどうか。
 * 表していれば、その理由を返す。そうでなければ（reportmd が動いて終わった）null。
 *   'no-docker'：docker コマンドが見つからない（WSL のシェルの「not found」や、Docker Desktop の WSL integration が
 *                オフのときに WSL の中の docker が出す案内）
 *   'no-permission'：Docker を使う権限がない（Linux で docker グループに入っていない）
 *   'no-daemon'：Docker が動いていない
 *   'no-image'：イメージがない
 *   'docker-error'：そのほか、docker run がコンテナを動かせなかった（終了コード 125）
 * docker run は、コンテナを動かせなかったとき終了コード 125 で終わる（reportmd 自身の終了コードは 0〜2）。
 * Docker が動いていない・権限がないときの終了コードは、版や OS によって 1 のこともあるので、文言で見分ける。
 * ただし、終了コードが 125 でなければ、出力の最初の行（wsl: や WARNING: で始まる警告と空行は飛ばす）が
 * docker 自身のエラーの形（docker: を付けることもある）のときに限る。reportmd の出力（文書を引用したエラーなど）に同じ文言があっても、Docker の問題とはしない
 * （docker がコンテナを動かせなかったときは、reportmd は何も出力していないので、docker のエラーが最初の行になる）。
 * @param {string} text docker の出力（標準出力と標準エラー出力をまとめたもの）
 * @param {number | null} exitCode
 * @returns {'no-docker' | 'no-permission' | 'no-daemon' | 'no-image' | 'docker-error' | null}
 */
function dockerFailure(text, exitCode) {
  if (exitCode === 0 || exitCode === null) return null;
  if (exitCode === 127 && /docker: (?:command )?not found/.test(text)) return 'no-docker';
  if (/The command 'docker' could not be found in this WSL/.test(text)) return 'no-docker';
  // docker のエラーより前に出ることがある行（WSL の wsl.exe の警告、docker の「WARNING: Error loading config
  // file」などの警告、空行）は飛ばす
  const first = text.split(/\r?\n/).find((line) => !/^\s*$|^\s*(?:wsl|warning):/i.test(line))?.trimStart() || '';
  const fromDocker = (pattern) => (exitCode === 125 ? pattern.test(text) : new RegExp(`^(?:docker: )?(?:${pattern.source})`, 'i').test(first));
  if (fromDocker(/permission denied while trying to connect to the docker/i)) return 'no-permission';
  if (fromDocker(/Cannot connect to the Docker daemon|failed to connect to the docker API|error during connect/i)) return 'no-daemon';
  if (exitCode !== 125) return null;
  if (/No such image|Unable to find image|pull access denied/i.test(text)) return 'no-image';
  return 'docker-error';
}

/**
 * isNotFound は、実行の結果が「reportmd が見つからない」ことを表しているかどうか。
 * 直接実行した場合は spawn の ENOENT、WSL を通した場合はシェルの終了コード 127。
 * @param {{errorCode?: string, exitCode: number | null, wsl: boolean}} result
 * @returns {boolean}
 */
function isNotFound(result) {
  return result.errorCode === 'ENOENT' || (result.wsl && result.exitCode === 127);
}

module.exports = {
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
};
