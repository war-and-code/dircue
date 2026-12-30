"""Exercise the installed Python API under the native wheel's isolated interpreter."""
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
from unittest import mock

OUTPUTS = {'snapshot_base', 'snapshot_head', 'map', 'scope', 'compare', 'reconcile'}
CHECKS = ['installed_import', 'py.typed', 'version', 'run', 'snapshot_cache_and_limits',
          'map', 'scope', 'compare_paths', 'compare_memory', 'repeatable_attachments',
          'bound_match', 'reject_profile_comparison', 'nonzero_exit', 'timeout_exception']


def require(condition, message):
    if not condition:
        raise ValueError(message)


def check_errors(dircue, source):
    # The source was removed. A nonzero exit must survive even with no JSON.
    unchecked = dircue.run(['snapshot', '--json', '--', source], check=False)
    require(unchecked.returncode != 0, 'missing source unexpectedly succeeded')
    try:
        dircue.snapshot(source)
    except dircue.DircueError as error:
        require(type(error) is dircue.DircueError and error.argv == tuple(unchecked.args)
                and error.returncode == unchecked.returncode and error.stdout == unchecked.stdout
                and error.stderr == unchecked.stderr and source.name not in str(error),
                'nonzero exit diagnostics differ')
    else:
        raise ValueError('nonzero exit was ignored')

    # Inject the subprocess exception instead of racing a fast native process.
    with mock.patch.object(subprocess, 'run', side_effect=subprocess.TimeoutExpired([], 1)) as invoke:
        try:
            dircue.version(timeout=1)
        except dircue.DircueTimeoutError as error:
            require(error.returncode is None and invoke.call_args.kwargs['timeout'] == 1,
                    'timeout handling differs')
        else:
            raise ValueError('timeout was ignored')


def exercise(version, area):
    import dircue

    package = Path(dircue.__file__).resolve().parent
    binary = Path(dircue.get_binary_path()).resolve()
    require(sys.flags.isolated and sys.prefix != sys.base_prefix
            and package.is_relative_to(Path(sys.prefix).resolve()) and binary.is_relative_to(package),
            'expected a wheel installed in the isolated environment')
    require((package / 'py.typed').is_file(), 'missing Python type marker')
    require(dircue.version() == version, 'installed Python version differs')
    process = dircue.run(['--version'], cwd=area, timeout=30)
    require(process.returncode == 0 and process.stdout.strip() == 'dircue ' + version
            and Path(process.args[0]).resolve() == binary, 'bundled binary invocation differs')

    digests = {}

    def parity(name, arguments, *results):
        output = subprocess.run([binary, *arguments], cwd=area, check=True,
                                capture_output=True, timeout=30).stdout
        expected = json.loads(output)
        require(all(result == expected for result in results), name + ' API and CLI output differ')
        digests[name] = hashlib.sha256(output).hexdigest()
        return output

    source = area / 'source & $special [files]'
    app = source / 'app'
    app.mkdir(parents=True)
    cache = area / 'fact cache'
    (app / 'index.js').write_bytes(b'console.log(1)\n')

    def capture(name, dependency):
        manifest = {'name': 'example', 'version': '1.0.0', 'dependencies': {'left-pad': dependency}}
        (app / 'package.json').write_bytes(json.dumps(manifest).encode())
        result = dircue.snapshot(source.name, cwd=area, source='directory', sections=['projects'],
                                 resolution_units=True, targets=True, content=True, cache_dir=cache,
                                 cpu_limit=1, memory_limit='64MiB', timeout=30)
        require(result['kind'] == 'snapshot' and result['targets']['entries'] and any(cache.iterdir()),
                'missing live snapshot evidence')
        output = parity(name, ['snapshot', '--source=directory', '--projects', '--resolution-units',
                               '--targets', '--content', '--cache', cache, '--cpu-limit=1',
                               '--memory-limit=64MiB', '--json', '--', source.name], result)
        path = area / (name + ' & saved.json')
        path.write_bytes(output)
        return path, result

    base, base_data = capture('snapshot_base', '1.3.0')
    head, head_data = capture('snapshot_head', '1.3.1')
    parity('map', ['map', '--source=directory', '--json', '--', source],
           dircue.map(source, source='directory'))
    parity('scope', ['map', 'scope', '--source=directory', '--subtree=app', '--json', '--', source],
           dircue.scope(source, source='directory', subtree='app'))
    shutil.rmtree(source)
    try:
        dircue.compare_snapshots(base_data['profile'], head_data['profile'])
    except dircue.DircueDecodeError as error:
        require(error.returncode == 0, 'expected successful aggregate comparison')
    else:
        raise ValueError('aggregate profiles passed as snapshots')
    comparison = dircue.compare_snapshots(base, head)
    parity('compare', ['compare', '--json', '--', base, head], comparison,
           dircue.compare_snapshots(base_data, head.read_bytes()))
    require(comparison['resolution_units']['units'][0]['dependency_delta']['changed'],
            'saved comparison missed the changed dependency')

    first = area / 'first & report.json'
    second = area / 'second report.json'
    first.write_bytes(b'{"bomFormat":"CycloneDX","specVersion":"1.5","components":[]}\n')
    second.write_bytes(b'{"bomFormat":"CycloneDX","specVersion":"1.6","components":['
                       b'{"type":"library","name":"left-pad","version":"1.3.1","purl":"pkg:npm/left-pad@1.3.1"}]}\n')
    bindings = [{'member_id': 'app/package.json', 'scope': 'all',
                 'snapshot_sha256': digests['snapshot_head'],
                 'report_sha256': hashlib.sha256(second.read_bytes()).hexdigest()}]
    claims = area / 'report bindings.json'
    claims.write_bytes(json.dumps(bindings).encode())
    reports = dircue.reconcile(head_data, [first, ('cyclonedx-json', second.read_bytes())], bindings=bindings)
    require(reports['summary']['unique_matches'] == 1, 'lost digest-bound package match')
    parity('reconcile', ['reconcile', '--attach', 'cyclonedx-json=' + str(first),
                         '--attach', 'cyclonedx-json=' + str(second), '--bindings', claims,
                         '--json', '--', head], reports, dircue.reconcile(head, [first, second], bindings=claims))
    require(len(reports['reports']) == 2 and not source.exists(), 'offline report coverage differs')
    check_errors(dircue, source)
    return {'version': version, 'checks': CHECKS, 'stdout_sha256': digests,
            'source_removed_before_compare': True}


if __name__ == '__main__':
    with tempfile.TemporaryDirectory(prefix='dircue API ') as temporary:
        print(json.dumps(exercise(sys.argv[1], Path(temporary).resolve())))
