<?php
// /usr/local/etc/lerd/devtools-collector.php
//
// Framework-neutral collector loaded lazily by the lerd_devtools extension
// when it observes a shared library (Symfony Mailer today). It extracts the
// event data in PHP and ships it to the same socket as everything else, so a
// single engine seam covers every framework that uses that library. The
// extension only invokes this for kinds no framework adapter has claimed, so
// there's no double capture. Must never throw or emit output.

namespace Lerd\Collector;

if (defined(__NAMESPACE__ . '\\LOADED')) {
    return;
}
const LOADED = 1;

// PAYLOAD_KEYS caps a whole payload; PAYLOAD_NESTED caps how much of one
// object inside it is described.
const PAYLOAD_KEYS = 60;
const PAYLOAD_NESTED = 20;

// host resolves the capture socket. Both the devtools ini (lerd.devtools_host)
// and the dump ini (lerd.dump_host) point at the same socket, and either may be
// the one present, so we accept both keys plus their env-var overrides for
// CLI/tinker. This is the single transport target for every captured kind.
// Kept 7.2-parse-safe: this file is also required by the debug bridge's
// auto_prepend, which runs on every PHP version lerd builds down to 7.2.
function host(): string
{
    foreach (['LERD_DEVTOOLS_HOST', 'LERD_DUMP_HOST'] as $envKey) {
        $v = getenv($envKey);
        if ($v !== false && $v !== '') {
            return $v;
        }
    }
    foreach (['lerd.devtools_host', 'lerd.dump_host'] as $cfgKey) {
        $v = \get_cfg_var($cfgKey);
        if (is_string($v) && $v !== '') {
            return $v;
        }
    }
    return '';
}

// send ships one event on the worker's connection, kept across requests since
// one closed per request left a TCP port in TIME_WAIT on macOS. One lerd-ui closed
// for idling is reopened; a short write closes it so no event lands mid-line.
function send(array $payload): void
{
    static $sock = null, $pid = 0;
    $t = host();
    if ($t === '') {
        return;
    }
    if (strpos($t, '://') === false) {
        $t = 'tcp://' . $t;
    }
    $line = \json_encode($payload, \JSON_UNESCAPED_SLASHES | \JSON_PARTIAL_OUTPUT_ON_ERROR);
    if ($line === false) {
        return;
    }
    $line .= "\n";
    // A forked child would interleave its lines with the parent's.
    if ($sock !== null && ($pid !== \getmypid() || @\feof($sock))) {
        @\fclose($sock);
        $sock = null;
    }
    for ($attempt = 0; $attempt < 2; $attempt++) {
        $fresh = $sock === null;
        if ($fresh) {
            $sock = @\stream_socket_client($t, $errno, $errstr, 0.05, \STREAM_CLIENT_CONNECT | \STREAM_CLIENT_PERSISTENT) ?: null;
            if ($sock === null) {
                return;
            }
            @\stream_set_timeout($sock, 0, 50000);
            $pid = \getmypid();
        }
        if (@\fwrite($sock, $line) === \strlen($line)) {
            return;
        }
        @\fclose($sock);
        $sock = null;
        if ($fresh) {
            return;
        }
    }
}

function lerd_var(string $key): string
{
    if (!empty($_SERVER[$key])) {
        return (string) $_SERVER[$key];
    }
    $env = getenv($key);
    return $env === false ? '' : $env;
}

function new_id(): string
{
    try {
        return bin2hex(random_bytes(12));
    } catch (\Throwable $_) {
        return (string) (microtime(true) * 1000) . '-' . mt_rand();
    }
}

// rid groups an event with the others from the same run. The extension stamps
// one id per request (or per CLI process); a long-running worker overrides it
// per message so each job is its own group instead of a whole shift's work
// landing in one.
function rid(): string
{
    if (!empty($GLOBALS['__lerd_rid'])) {
        return (string) $GLOBALS['__lerd_rid'];
    }
    return defined('LERD_DEVTOOLS_RID') ? (string) \LERD_DEVTOOLS_RID : new_id();
}

// full reports whether this process captures every kind. A queue or scheduler
// worker reports only its jobs unless the user opted into full worker capture:
// everything else it does is background polling that would bury the request
// being debugged. Without LERD_DEVTOOLS_JOBS there is no jobs-only mode to be
// in, either because the extension predates it or because it isn't loaded at
// all, as when the debug bridge requires this file for its transport.
function full(): bool
{
    if (!defined('LERD_DEVTOOLS_JOBS')) {
        return true;
    }
    return defined('LERD_DEVTOOLS_ON') && \LERD_DEVTOOLS_ON;
}

function ts(): string
{
    $now = microtime(true);
    $ms = (int) (($now - floor($now)) * 1000);
    return gmdate('Y-m-d\TH:i:s.', (int) $now) . sprintf('%03dZ', $ms);
}

// in_test reports whether this process is a test run. PHPUnit's own bootstrap
// defines PHPUNIT_COMPOSER_INSTALL and Pest runs on PHPUnit, so the signal is
// ecosystem-level rather than tied to any framework.
function in_test(): bool
{
    return defined('PHPUNIT_COMPOSER_INSTALL') || class_exists('PHPUnit\\Framework\\TestCase', false);
}

// detect_site names the site an event belongs to: the lerd-injected LERD_SITE
// wins, then the working-directory basename for CLI, then the parent of the
// document root for web requests that didn't get the param.
function detect_site(): string
{
    $v = lerd_var('LERD_SITE');
    if ($v !== '') {
        return $v;
    }
    if (\PHP_SAPI === 'cli') {
        $cwd = @getcwd();
        return $cwd ? basename($cwd) : '';
    }
    if (!empty($_SERVER['DOCUMENT_ROOT'])) {
        return basename(dirname($_SERVER['DOCUMENT_ROOT']));
    }
    return '';
}

// condense_arg keeps short arguments intact and elides long values, so
// "--queue=high" survives but tinker's "--execute=<code>" reads "--execute=...":
// the command names the run, the event's src/data carry the exact detail.
function condense_arg(string $arg): string
{
    if (strlen($arg) <= 32) {
        return $arg;
    }
    $eq = strpos($arg, '=');
    if ($eq !== false && $eq < 32) {
        return substr($arg, 0, $eq + 1) . '...';
    }
    return substr($arg, 0, 29) . '...';
}

// command_line names the CLI invocation an event came from, e.g.
// "artisan queue:work --queue=high". Condensed per argument and capped so a
// long invocation can't bloat the context of every event the process emits.
function command_line(): string
{
    $argv = $_SERVER['argv'] ?? null;
    if (!is_array($argv) || !isset($argv[0])) {
        return '';
    }
    $parts = [basename((string) $argv[0])];
    foreach (array_slice($argv, 1) as $arg) {
        $parts[] = condense_arg((string) $arg);
    }
    $line = trim(implode(' ', $parts));
    return strlen($line) > 120 ? substr($line, 0, 117) . '...' : $line;
}

function context(): array
{
    $ctx = [
        'type'   => \PHP_SAPI === 'cli' ? 'cli' : 'fpm',
        'site'   => detect_site(),
        'branch' => lerd_var('LERD_BRANCH'),
        'instance' => lerd_var('LERD_INSTANCE'),
        'rid'    => rid(),
        'pid'    => getmypid() ?: 0,
    ];
    if (\PHP_SAPI !== 'cli') {
        $ctx['domain']  = isset($_SERVER['HTTP_HOST']) ? (string) $_SERVER['HTTP_HOST'] : '';
        $ctx['request'] = isset($_SERVER['REQUEST_METHOD'])
            ? $_SERVER['REQUEST_METHOD'] . ' ' . ($_SERVER['REQUEST_URI'] ?? '')
            : '';
    } else {
        // The CLI counterpart of request: what a console event points at.
        $ctx['command'] = command_line();
    }
    $worker = defined('LERD_DEVTOOLS_WORKER') ? (string) \LERD_DEVTOOLS_WORKER : '';
    if ($worker !== '') {
        $ctx['worker'] = $worker;
    }
    if (in_test()) {
        $ctx['test'] = true;
    }
    return array_filter($ctx, static function ($v) {
        return $v !== '' && $v !== null;
    });
}

// installed_dirs returns every directory Composer put a package in, read once
// per process from the project's installed map. The root package is excluded:
// it is the project itself, and everything sits under it.
function installed_dirs(): array
{
    static $dirs = null;
    if ($dirs !== null) {
        return $dirs;
    }
    $dirs = [];
    $dir = $_SERVER['DOCUMENT_ROOT'] ?? '';
    if ($dir === '') {
        $dir = getcwd() ?: '';
    }
    for ($up = 0; $up < 8 && $dir !== '' && $dir !== DIRECTORY_SEPARATOR; $up++) {
        $map = $dir . '/vendor/composer/installed.php';
        if (is_file($map)) {
            $installed = @include $map;
            $root = isset($installed['root']['install_path']) ? realpath($installed['root']['install_path']) : false;
            foreach ($installed['versions'] ?? [] as $pkg) {
                $path = isset($pkg['install_path']) ? realpath($pkg['install_path']) : false;
                if ($path !== false && $path !== $root) {
                    $dirs[] = $path . DIRECTORY_SEPARATOR;
                }
            }
            break;
        }
        $dir = dirname($dir);
    }
    return $dirs;
}

// is_dependency reports whether a file belongs to something the project
// installed rather than to code its developer wrote.
//
// The test used to be the literal path /vendor/, which misses a framework whose
// own core is a package placed elsewhere: Drupal core installs at web/core, so
// every query resolved to the database layer inside it and nothing lerd
// reported about a query said which code had run it.
function is_dependency(string $file): bool
{
    if (strpos($file, '/vendor/') !== false) {
        return true;
    }
    foreach (installed_dirs() as $dir) {
        if (strpos($file, $dir) === 0) {
            return true;
        }
    }
    return false;
}

function backtrace(): array
{
    $bt = debug_backtrace(\DEBUG_BACKTRACE_IGNORE_ARGS, 50);
    $trace = [];
    $src = null;
    $fallback = null;
    foreach ($bt as $f) {
        if (!isset($f['file'])) {
            continue;
        }
        $file = $f['file'];
        // Skip our own plumbing and the dumper internals so the resolved
        // src/trace points at the caller's code, not the capture machinery.
        if (strpos($file, 'devtools-collector.php') !== false
            || strpos($file, 'dump-bridge.php') !== false
            || strpos($file, 'symfony/var-dumper') !== false) {
            continue;
        }
        $line = $f['line'] ?? 0;
        $func = (isset($f['class']) ? $f['class'] . ($f['type'] ?? '::') : '') . ($f['function'] ?? '');
        $trace[] = ['file' => $file, 'line' => $line, 'func' => $func];
        if ($fallback === null) {
            $fallback = ['file' => $file, 'line' => $line];
        }
        if ($src === null && !is_dependency($file)) {
            $src = ['file' => $file, 'line' => $line];
        }
    }
    return ['src' => $src ?? $fallback ?? ['file' => '', 'line' => 0], 'trace' => $trace];
}

function emit(string $kind, array $data): void
{
    try {
        $bt = backtrace();
        emit_with($kind, $data, $bt['src'], $bt['trace']);
    } catch (\Throwable $_) {
    }
}

// emit_with is emit for an event whose origin is not the call that captured it:
// a throwable carries the frames it was thrown from, and reporting the line
// that handed it to Sentry instead would name the reporting, not the fault.
function emit_with(string $kind, array $data, array $src, array $trace): void
{
    try {
        $data['trace'] = $trace;
        send([
            'v'    => 1,
            'id'   => new_id(),
            'ts'   => ts(),
            'kind' => $kind,
            'ctx'  => context(),
            'src'  => $src,
            'data' => $data,
        ]);
    } catch (\Throwable $_) {
    }
}

// request_end reports what a web request cost PHP: how long it ran, its peak
// memory and, when nginx says when it handed the request on, how long it waited
// for a free FPM worker. It runs at shutdown, after the response is sent.
function request_end(): void
{
    try {
        $start = isset($_SERVER['REQUEST_TIME_FLOAT']) ? (float) $_SERVER['REQUEST_TIME_FLOAT'] : 0.0;
        if ($start <= 0) {
            return;
        }
        $data = [
            'time_ms'     => round((microtime(true) - $start) * 1000, 3),
            'memory_peak' => memory_get_peak_usage(true),
        ];
        if (!empty($_SERVER['LERD_NGINX_SENT'])) {
            $data['queue_ms'] = max(0.0, round(($start - (float) $_SERVER['LERD_NGINX_SENT']) * 1000, 3));
        }
        emit('request', $data);
    } catch (\Throwable $_) {
    }
}

// render_var renders one variable to the text a dump shows, through Symfony's
// cloner when the project has it and through print_r when it does not. Every
// capture that ships a whole value goes through here, so dump(), dd() and a
// ray() all read the same way.
function render_var($var): string
{
    if (!class_exists(\Symfony\Component\VarDumper\Cloner\VarCloner::class, true)
        || !class_exists(\Symfony\Component\VarDumper\Dumper\CliDumper::class, true)) {
        return is_scalar($var) ? (string) $var : print_r($var, true);
    }
    $cloner = new \Symfony\Component\VarDumper\Cloner\VarCloner();
    $maxItems = (int) (getenv('LERD_DUMP_MAX_ITEMS') ?: 2500);
    $cloner->setMaxItems($maxItems > 0 ? $maxItems : 2500);
    $cloner->setMaxString(4096);
    $dumper = new \Symfony\Component\VarDumper\Dumper\CliDumper();
    $dumper->setColors(false);
    $rendered = $dumper->dump($cloner->cloneVar($var), true);
    return is_string($rendered) ? $rendered : '';
}

// send_dump ships one variable as a dump event. The dump envelope (top-level
// label and text) differs from the structured kinds, so it is built here rather
// than through emit(); everything else is the same transport.
function send_dump($var, $label = null): void
{
    send_text(render_var($var), $label);
}

// send_text is send_dump for a value that is already the text to show.
function send_text(string $text, $label = null): void
{
    try {
        $bt = backtrace();
        send([
            'v'     => 1,
            'id'    => new_id(),
            'ts'    => ts(),
            'kind'  => 'dump',
            'ctx'   => context(),
            'src'   => $bt['src'],
            'label' => $label,
            'text'  => $text,
        ]);
    } catch (\Throwable $_) {
        // never throw out of a debug bridge
    }
}

// preview_value renders one view variable as a short label, enough to tell a
// string from a 40-item collection from a model.
//
// The values themselves are not shipped: view data is a whole page payload on
// an Inertia app and routinely holds the authenticated user, so the shape is
// both the useful part and the safe one.
function preview_value($v): string
{
    if ($v === null) {
        return 'null';
    }
    if (is_bool($v)) {
        return $v ? 'true' : 'false';
    }
    if (is_int($v) || is_float($v)) {
        return (string) $v;
    }
    if (is_string($v)) {
        return strlen($v) > 160 ? '"' . substr($v, 0, 157) . '..."' : '"' . $v . '"';
    }
    if (is_array($v)) {
        return 'array(' . count($v) . ')';
    }
    if ($v instanceof \Closure) {
        return 'Closure';
    }
    if (is_object($v)) {
        $class = get_class($v);
        $pos = strrpos($class, '\\');
        $short = $pos === false ? $class : substr($class, $pos + 1);
        // An enum is its case, not its class: "ProgramStatus::Published" says
        // what a bare class name cannot. The backing value is added only when
        // it differs from the case name, which is usually is not the case.
        if ($v instanceof \UnitEnum) {
            $label = $short . '::' . $v->name;
            if ($v instanceof \BackedEnum && (string) $v->value !== $v->name) {
                $label .= ' (' . $v->value . ')';
            }
            return $label;
        }
        // A model says which record it is. The key is what a queued job is
        // really carrying, and it costs nothing to read.
        if (method_exists($v, 'getKey')) {
            try {
                $key = $v->getKey();
                if (is_scalar($key) && (string) $key !== '') {
                    return $short . ' #' . $key;
                }
            } catch (\Throwable $_) {
            }
        }
        if ($v instanceof \Countable) {
            try {
                return $short . '(' . count($v) . ')';
            } catch (\Throwable $_) {
                return $short;
            }
        }
        return $short;
    }
    return gettype($v);
}

// preview_data labels the variables a template was actually given, capped so
// one view with a large context cannot dominate the buffer. Whatever the
// environment injects into every template is subtracted, along with the
// underscore-prefixed names the engine reserves, so what is left is what the
// developer passed to this one.
function preview_data($data, array $globals = []): array
{
    $out = [];
    if (!is_array($data)) {
        return $out;
    }
    foreach ($data as $k => $v) {
        if (count($out) >= 40) {
            break;
        }
        $key = (string) $k;
        if (strncmp($key, '_', 1) === 0 || array_key_exists($key, $globals)) {
            continue;
        }
        try {
            $out[$key] = preview_value($v);
        } catch (\Throwable $_) {
            $out[$key] = '?';
        }
    }
    return $out;
}

// twig_globals is what the environment adds to every template, so it can be
// told apart from this template's own context.
function twig_globals($env): array
{
    try {
        if (is_object($env) && method_exists($env, 'getGlobals')) {
            $g = $env->getGlobals();
            return is_array($g) ? $g : [];
        }
    } catch (\Throwable $_) {
    }
    return [];
}

function addrs($list): array
{
    $out = [];
    if (is_iterable($list)) {
        foreach ($list as $a) {
            $out[] = is_object($a) && method_exists($a, 'getAddress') ? $a->getAddress() : (string) $a;
        }
    }
    return $out;
}

// mail extracts a Symfony\Component\Mime\Email passed to Mailer::send. A raw
// RawMessage without these accessors is skipped.
function mail($message): void
{
    if (!is_object($message) || !method_exists($message, 'getSubject')) {
        return;
    }
    $html = method_exists($message, 'getHtmlBody') ? (string) $message->getHtmlBody() : '';
    if ($html === '' && method_exists($message, 'getTextBody')) {
        $html = (string) $message->getTextBody();
    }
    emit('mail', [
        'subject' => (string) $message->getSubject(),
        'to'      => addrs(method_exists($message, 'getTo') ? $message->getTo() : []),
        'from'    => addrs(method_exists($message, 'getFrom') ? $message->getFrom() : []),
        'cc'      => addrs(method_exists($message, 'getCc') ? $message->getCc() : []),
        'html'    => substr($html, 0, 20000),
    ]);
}

// view extracts one Twig render. $env is the Twig\Environment, $name the
// template (string or TemplateWrapper), $context the variables passed in. The
// loader resolves the on-disk .twig source path so the UI can link to it, the
// same as Blade getPath() does for Laravel.
function view($env, $name, $context): void
{
    $tpl = is_object($name) && method_exists($name, 'getTemplateName')
        ? (string) $name->getTemplateName()
        : (string) $name;
    if ($tpl === '' || strncmp($tpl, '@WebProfiler', 12) === 0) {
        return;
    }
    $path = '';
    try {
        if (is_object($env) && method_exists($env, 'getLoader')) {
            $source = $env->getLoader()->getSourceContext($tpl);
            if (is_object($source) && method_exists($source, 'getPath')) {
                $path = (string) $source->getPath();
            }
        }
    } catch (\Throwable $_) {
    }
    $preview = preview_data($context, twig_globals($env));
    emit('view', ['name' => $tpl, 'path' => $path, 'data_keys' => array_keys($preview), 'data_preview' => $preview]);
}

// event captures one Symfony event dispatch. $event is the event object, $name
// the explicit event name (Symfony falls back to the class when null). We keep
// application events and drop the framework lifecycle noise (kernel.*, console.*
// and the component/library internal events), mirroring the Laravel filter.
function event($event, $name): void
{
    $cls = is_object($event) ? get_class($event) : '';
    $evt = (is_string($name) && $name !== '') ? $name : $cls;
    if ($evt === '') {
        return;
    }
    if (worker_job($event, $cls)) {
        return;
    }
    if (!full()) {
        return;
    }
    static $noise = ['kernel.', 'console.', 'Symfony\\', 'Twig\\', 'Doctrine\\'];
    foreach ($noise as $prefix) {
        if (strncmp($evt, $prefix, strlen($prefix)) === 0) {
            return;
        }
    }
    emit('event', ['name' => $evt]);
}

// trait_property_names collects what the traits a class uses contribute. A
// trait's properties are declared on the using class, so without this they read
// as the job's own: Laravel's Queueable alone would put thirteen of them in
// front of the two arguments the job was actually given.
function trait_property_names($ref): array
{
    $names = [];
    $pending = $ref->getTraits();
    while ($pending) {
        $trait = array_pop($pending);
        foreach ($trait->getProperties() as $prop) {
            $names[$prop->getName()] = true;
        }
        foreach ($trait->getTraits() as $nested) {
            $pending[] = $nested;
        }
    }
    return $names;
}

// preview_payload labels what a job was handed: an array's entries, or the
// properties an object declares itself. Values go through preview_value, so an
// id stays an id and a model is named rather than dumped, which is the same
// rule the view lens follows and for the same reason: a queued job routinely
// carries the authenticated user.
//
// Only properties declared on the object's own class are read. A job extending
// a framework base class would otherwise report that base class's plumbing
// alongside the two arguments its author actually passed.
function preview_payload($subject): array
{
    $out = [];
    if (is_array($subject)) {
        foreach ($subject as $k => $v) {
            append_preview($out, (string) $k, $v);
        }
        return $out;
    }
    if (!is_object($subject) || $subject instanceof \Closure) {
        return [];
    }
    foreach (own_properties($subject) as $k => $v) {
        append_preview($out, $k, $v);
    }
    return $out;
}

// own_properties returns the values a class declares itself, skipping what a
// trait contributed and what a parent class owns: both are framework plumbing
// rather than what this job was given.
function own_properties($subject): array
{
    $out = [];
    try {
        $ref = new \ReflectionObject($subject);
        $own = get_class($subject);
        $fromTrait = trait_property_names($ref);
        foreach ($ref->getProperties() as $prop) {
            if ($prop->isStatic() || $prop->getDeclaringClass()->getName() !== $own) {
                continue;
            }
            if (isset($fromTrait[$prop->getName()])) {
                continue;
            }
            // Before 8.1 even isInitialized() throws on a private property without this;
            // it is a no-op after that and deprecated from 8.5.
            if (\PHP_VERSION_ID < 80100) {
                $prop->setAccessible(true);
            }
            if (method_exists($prop, 'isInitialized') && !$prop->isInitialized($subject)) {
                continue;
            }
            $out[$prop->getName()] = $prop->getValue($subject);
        }
    } catch (\Throwable $_) {
    }
    return $out;
}

// object_detail describes what one object inside a payload holds: a model's
// stored attributes where it has them, otherwise the properties its class
// declares itself. Without this a job carrying a model reports only its type,
// which does not say which record the job is about.
//
// Attributes are read from what the model already has loaded, never through an
// accessor or a relation, so describing a payload cannot put a query on the
// database. Whatever the model hides, a password or a remember token, is left
// out on its own say-so.
function object_detail($subject): array
{
    $out = [];
    try {
        if (method_exists($subject, 'getAttributes')) {
            $attributes = $subject->getAttributes();
            if (!is_array($attributes)) {
                return [];
            }
            $hidden = method_exists($subject, 'getHidden') ? $subject->getHidden() : [];
            $hidden = is_array($hidden) ? array_flip($hidden) : [];
            foreach ($attributes as $k => $v) {
                if (count($out) >= PAYLOAD_NESTED) {
                    break;
                }
                if (isset($hidden[$k])) {
                    continue;
                }
                $out[(string) $k] = preview_value($v);
            }
            return $out;
        }
        foreach (own_properties($subject) as $k => $v) {
            if (count($out) >= PAYLOAD_NESTED) {
                break;
            }
            $out[$k] = preview_value($v);
        }
    } catch (\Throwable $_) {
    }
    return $out;
}

// append_preview writes one payload entry: the value's own label, and for an
// object the data one level down under dotted keys ("program.name"). One level
// only, since those nested values are labelled by preview_value rather than
// expanded again, so an object graph can never be walked.
function append_preview(array &$out, string $name, $value): void
{
    if (count($out) >= PAYLOAD_KEYS) {
        return;
    }
    try {
        $out[$name] = preview_value($value);
    } catch (\Throwable $_) {
        $out[$name] = '?';
        return;
    }
    // An enum is already fully described by its label; its name and value
    // properties would only repeat it.
    if (!is_object($value) || $value instanceof \Closure || $value instanceof \UnitEnum) {
        return;
    }
    foreach (object_detail($value) as $k => $v) {
        if (count($out) >= PAYLOAD_KEYS) {
            return;
        }
        $out[$name . '.' . $k] = $v;
    }
}

// envelope_class names the message inside a Messenger envelope, which is what
// the developer wrote; the envelope itself is transport bookkeeping.
function envelope_class($envelope): string
{
    $inner = envelope_message($envelope);
    return is_object($inner) ? get_class($inner) : '';
}

// envelope_message unwraps a Messenger envelope to the message inside it, and
// hands back anything that is not one unchanged.
function envelope_message($envelope)
{
    if (is_object($envelope) && method_exists($envelope, 'getMessage')) {
        $inner = $envelope->getMessage();
        if (is_object($inner)) {
            return $inner;
        }
    }
    return $envelope;
}

// job_elapsed measures the job that just finished. A worker runs one message at
// a time, so a single start stamp is all the bookkeeping this needs.
function job_elapsed(): float
{
    $start = $GLOBALS['__lerd_job_start'] ?? 0.0;
    return $start > 0 ? round((microtime(true) - $start) * 1000, 3) : 0.0;
}

// worker_job turns Symfony Messenger's worker lifecycle into job events. The
// bus seam only says a message was dispatched; these three say what the worker
// then did with it, which is the half that is invisible without a dashboard.
// Reports whether the event was one of them, so the caller stops there.
function worker_job($event, string $cls): bool
{
    static $states = [
        'Symfony\\Component\\Messenger\\Event\\WorkerMessageReceivedEvent' => 'processing',
        'Symfony\\Component\\Messenger\\Event\\WorkerMessageHandledEvent'  => 'processed',
        'Symfony\\Component\\Messenger\\Event\\WorkerMessageFailedEvent'   => 'failed',
    ];
    if (!isset($states[$cls]) || !is_object($event) || !method_exists($event, 'getEnvelope')) {
        return false;
    }
    $status = $states[$cls];
    if ($status === 'processing') {
        // Each message is its own group, the way the Laravel adapter does it.
        $GLOBALS['__lerd_rid'] = new_id();
        $GLOBALS['__lerd_job_start'] = microtime(true);
    }
    $envelope = $event->getEnvelope();
    $data = ['class' => envelope_class($envelope), 'status' => $status];
    $payload = preview_payload(envelope_message($envelope));
    if ($payload) {
        $data['payload'] = $payload;
    }
    if (method_exists($event, 'getReceiverName')) {
        $queue = (string) $event->getReceiverName();
        if ($queue !== '') {
            $data['queue'] = $queue;
        }
    }
    if ($status !== 'processing') {
        $data['time_ms'] = job_elapsed();
    }
    if ($status === 'failed' && method_exists($event, 'getThrowable')) {
        $t = $event->getThrowable();
        $data['exception'] = $t instanceof \Throwable ? $t->getMessage() : '';
    }
    emit('job', $data);
    return true;
}

// job captures one message dispatched to the Symfony Messenger bus. A message
// can be dispatched raw or already wrapped in an Envelope, so we unwrap to the
// real message class. Status is "dispatched" since the bus only tells us a
// message was sent; what the worker then does with it comes from worker_job.
function job($message): void
{
    if (!is_object($message)) {
        return;
    }
    if ($message instanceof \Symfony\Component\Messenger\Envelope) {
        // A worker hands the envelope it received back to the bus to run the
        // handler, so a ReceivedStamp marks that redelivery rather than a new
        // dispatch: the worker lifecycle events already report it.
        if (method_exists($message, 'last')
            && $message->last('Symfony\\Component\\Messenger\\Stamp\\ReceivedStamp') !== null) {
            return;
        }
        $subject = envelope_message($message);
    } else {
        $subject = $message;
    }
    $data = ['class' => get_class($subject), 'status' => 'dispatched'];
    $payload = preview_payload($subject);
    if ($payload) {
        $data['payload'] = $payload;
    }
    emit('job', $data);
}

// seams returns the capture seams the store declared, parsed once per process
// from the file lerd writes next to this collector. One line each:
// kind|match|target|method|name. Keyed by method, since that is what the
// extension matched on; the target settles which one applies and the kind says
// what the call means.
function seams(): array
{
    static $parsed = null;
    if ($parsed !== null) {
        return $parsed;
    }
    $parsed = [];
    // The container mounts the assets at a fixed path; a PHP running on the
    // host has no such directory, so the location comes from the ini the way
    // the debug bridge reads it, and only then falls back to the mount. The
    // env override exists so the parsing and extraction can be exercised
    // without either.
    $path = getenv('LERD_DEVTOOLS_SEAMS');
    if (!is_string($path) || $path === '') {
        $assets = \get_cfg_var('lerd.assets_dir');
        if (!is_string($assets) || $assets === '') {
            $assets = '/usr/local/etc/lerd';
        }
        $path = $assets . '/devtools-seams.conf';
    }
    $lines = @file($path, \FILE_IGNORE_NEW_LINES | \FILE_SKIP_EMPTY_LINES);
    if (!is_array($lines)) {
        return $parsed;
    }
    foreach ($lines as $line) {
        if ($line === '' || $line[0] === '#') {
            continue;
        }
        $f = explode('|', $line);
        if (count($f) < 5 || $f[0] === '') {
            continue;
        }
        $parsed[strtolower($f[3])][] = ['kind' => $f[0], 'target' => $f[2], 'name' => $f[4]];
    }
    return $parsed;
}

// seam_for picks the seam that covers this call. is_a() with a string subject
// resolves a class, an interface and a parent alike, which is exactly the three
// ways a seam can be declared.
function seam_for(string $class, string $method, $self): array
{
    $candidates = seams();
    $key = strtolower($method);
    if (!isset($candidates[$key])) {
        return [];
    }
    foreach ($candidates[$key] as $seam) {
        if (strcasecmp($class, $seam['target']) === 0) {
            return $seam;
        }
        if (is_object($self) && is_a($self, $seam['target'])) {
            return $seam;
        }
    }
    return [];
}

// scalar_string renders a resolved seam value as the label the lens shows.
function scalar_string($v): string
{
    if (is_string($v)) {
        return $v;
    }
    if (is_int($v) || is_float($v)) {
        return (string) $v;
    }
    if (is_bool($v)) {
        return $v ? 'true' : 'false';
    }
    return is_object($v) ? get_class($v) : '';
}

// seam_value resolves a store-declared expression against the observed call:
// "this" or "arg:N", either optionally followed by ".method:getHook" or
// ".prop:queue". An object with no accessor yields its class, which is the name
// a queued job goes by.
function seam_value(string $expr, $self, array $args): string
{
    if ($expr === '') {
        return '';
    }
    $accessor = '';
    $dot = strpos($expr, '.');
    if ($dot !== false) {
        $accessor = substr($expr, $dot + 1);
        $expr = substr($expr, 0, $dot);
    }
    if ($expr === 'this') {
        $subject = $self;
    } elseif (strncmp($expr, 'arg:', 4) === 0) {
        $n = (int) substr($expr, 4);
        $subject = isset($args[$n]) ? $args[$n] : null;
    } else {
        return '';
    }
    if ($accessor === '') {
        return is_object($subject) ? get_class($subject) : scalar_string($subject);
    }
    if (!is_object($subject)) {
        return '';
    }
    try {
        if (strncmp($accessor, 'method:', 7) === 0) {
            $m = substr($accessor, 7);
            return method_exists($subject, $m) ? scalar_string($subject->$m()) : '';
        }
        if (strncmp($accessor, 'prop:', 5) === 0) {
            $prop = substr($accessor, 5);
            return isset($subject->$prop) ? scalar_string($subject->$prop) : '';
        }
    } catch (\Throwable $_) {
    }
    return '';
}

// seam_begin reports a store-declared job starting, and remembers it so the end
// observer can close it. A frame is pushed either way, so a call the extension
// observed but no seam claims cannot pop somebody else's.
function seam_begin($class, $method, $self, $args): void
{
    $seam = seam_for((string) $class, (string) $method, $self);
    $stack = isset($GLOBALS['__lerd_seam_stack']) ? $GLOBALS['__lerd_seam_stack'] : [];
    // A frame is pushed for a capture seam too: the extension observes the way
    // out of every seam it claimed, and an unbalanced stack would let that end
    // close a job that is still running.
    if (!$seam || $seam['kind'] !== 'job') {
        $stack[] = ['skip' => true];
        $GLOBALS['__lerd_seam_stack'] = $stack;
        if ($seam) {
            capture($seam['kind'], (string) $method, $self, is_array($args) ? $args : [], $seam['name']);
        }
        return;
    }
    $args = is_array($args) ? $args : [];
    $name = seam_value($seam['name'], $self, $args);
    if ($name === '') {
        $name = is_object($self) ? get_class($self) : (string) $class;
    }
    // What the job was handed: the first argument where the method takes one,
    // which is how a queue passes an item, and otherwise the job object's own
    // properties, which is where a job with a no-argument entry point keeps it.
    $payload = preview_payload(isset($args[1]) ? $args[1] : $self);
    // Each job is its own group, the way the Laravel adapter and the Messenger
    // worker events do it. The previous id is restored when this one ends, so a
    // job that runs inside another leaves the outer grouping intact.
    $previous = isset($GLOBALS['__lerd_rid']) ? $GLOBALS['__lerd_rid'] : '';
    $GLOBALS['__lerd_rid'] = new_id();
    $stack[] = ['skip' => false, 'class' => $name, 'start' => microtime(true), 'previous' => $previous, 'payload' => $payload];
    $GLOBALS['__lerd_seam_stack'] = $stack;
    $data = ['class' => $name, 'status' => 'processing'];
    if ($payload) {
        $data['payload'] = $payload;
    }
    emit('job', $data);
}

// seam_end closes the job seam_begin opened, as failed when the call is on its
// way out with an exception in flight, carrying that throwable's message.
function seam_end($class, $method, $failed, $error = ''): void
{
    $stack = isset($GLOBALS['__lerd_seam_stack']) ? $GLOBALS['__lerd_seam_stack'] : [];
    $frame = array_pop($stack);
    $GLOBALS['__lerd_seam_stack'] = $stack;
    if (!is_array($frame) || !empty($frame['skip'])) {
        return;
    }
    $data = [
        'class'   => $frame['class'],
        'status'  => $failed ? 'failed' : 'processed',
        'time_ms' => round((microtime(true) - $frame['start']) * 1000, 3),
    ];
    if (!empty($frame['payload'])) {
        $data['payload'] = $frame['payload'];
    }
    if ($failed && is_string($error) && $error !== '') {
        $data['exception'] = $error;
    }
    emit('job', $data);
    if ($frame['previous'] !== '') {
        $GLOBALS['__lerd_rid'] = $frame['previous'];
    }
}

// capture reports a call a store-declared capture seam claimed, where the whole
// event is the call itself rather than a span with a beginning and an end. The
// kind names the library; each one's extraction is its own function below.
function capture(string $kind, string $method, $self, array $args, string $name = ''): void
{
    if ($kind === 'ray') {
        ray($args);
        return;
    }
    if ($kind === 'log') {
        log_record($self, $args);
        return;
    }
    if ($kind === 'exception') {
        error_report($args, $name);
        return;
    }
    if ($kind === 'message') {
        notifier_message(isset($args[1]) ? $args[1] : null);
    }
}

// notifier_message reports one message an app sent to somebody: an SMS, a chat
// post, a push. Mail has had a lens since the window was built and everything
// else a site sends had none, even though it is the same question, did it go
// out and what did it say, asked of a different channel.
//
// Symfony's Notifier is where to take it: every transport it ships, Twilio,
// Vonage, Slack and the rest, is reached through the same two entry points, and
// each message answers the same small interface whatever channel it is for.
function notifier_message($message): void
{
    if (!is_object($message) || !method_exists($message, 'getSubject')) {
        return;
    }
    $data = ['channel' => message_channel(get_class($message))];
    $body = (string) $message->getSubject();
    if ($body !== '') {
        $data['body'] = $body;
    }
    // An SMS names the phone it is going to, everything else a recipient id.
    if (method_exists($message, 'getPhone')) {
        $data['to'] = (string) $message->getPhone();
    } elseif (method_exists($message, 'getRecipientId')) {
        $data['to'] = (string) $message->getRecipientId();
    }
    if (method_exists($message, 'getFrom')) {
        $from = (string) $message->getFrom();
        if ($from !== '') {
            $data['from'] = $from;
        }
    }
    if (method_exists($message, 'getTransport')) {
        $transport = (string) $message->getTransport();
        if ($transport !== '') {
            $data['transport'] = $transport;
        }
    }
    emit('message', $data);
}

// message_channel names the kind of message from its class, so SmsMessage is an
// sms and ChatMessage a chat, whatever namespace it came from.
function message_channel(string $class): string
{
    $short = strtolower(substr($class, strrpos($class, '\\') === false ? 0 : strrpos($class, '\\') + 1));
    if (substr($short, -7) === 'message') {
        $short = substr($short, 0, -7);
    }
    return $short !== '' ? $short : 'message';
}

// error_report reports what an app was about to send to an error monitor.
// Locally the report usually goes nowhere, there being no key configured, and
// where one is set it goes to a project nobody watches for a developer's own
// laptop, so the report that matters is the one in front of them.
//
// The two shapes a reporter hands over are a throwable, which is everything
// needed, and Sentry's event plus hint, which is where that SDK keeps the
// throwable while the event itself is still empty.
function error_report(array $args, string $source = ''): void
{
    $first = isset($args[1]) ? $args[1] : null;
    if ($first instanceof \Throwable) {
        throwable_event($first, 'error', $source);
        return;
    }
    sentry_event($args, $source);
}

// log_record reports one record written to a logger. Monolog is the seam every
// framework's logging ends up going through, and its entry point has carried
// the same three arguments since Monolog 1, so one capture covers the field.
// The level arrives as an integer on the older majors and as an enum on the
// newest, and the channel is the logger's own name.
function log_record($self, array $args): void
{
    $message = isset($args[2]) ? $args[2] : '';
    if (!is_string($message) || $message === '') {
        return;
    }
    $data = ['level' => log_level(isset($args[1]) ? $args[1] : null), 'message' => $message];
    if (is_object($self) && method_exists($self, 'getName')) {
        $channel = (string) $self->getName();
        if ($channel !== '') {
            $data['channel'] = $channel;
        }
    }
    // The context is what the developer chose to attach to the line, so it is
    // rendered in full the way a dump is, rather than reduced to its shape.
    if (isset($args[3]) && is_array($args[3]) && $args[3] !== []) {
        $data['context'] = rtrim(render_var($args[3]));
    }
    emit('log', $data);
}

// log_level names the severity a record was written at. Monolog 3 passes an
// enum, Monolog 1 and 2 an integer of their own scale, and either major accepts
// an RFC 5424 severity in place of one, which is the same range as the low end
// of theirs; the enum is asked first and the two scales are told apart by size,
// since Monolog's own start at 100.
function log_level($level): string
{
    if (is_object($level)) {
        if (method_exists($level, 'getName')) {
            return strtolower((string) $level->getName());
        }
        return isset($level->name) ? strtolower((string) $level->name) : '';
    }
    if (!is_int($level)) {
        return is_string($level) ? strtolower($level) : '';
    }
    static $monolog = [
        100 => 'debug', 200 => 'info', 250 => 'notice', 300 => 'warning',
        400 => 'error', 500 => 'critical', 550 => 'alert', 600 => 'emergency',
    ];
    static $rfc = [
        0 => 'emergency', 1 => 'alert', 2 => 'critical', 3 => 'error',
        4 => 'warning', 5 => 'notice', 6 => 'info', 7 => 'debug',
    ];
    if (isset($monolog[$level])) {
        return $monolog[$level];
    }
    return isset($rfc[$level]) ? $rfc[$level] : (string) $level;
}

// ray_silent reports a payload the Ray app draws rather than reads: a colour, a
// screen switch, a lock. There is nothing in one to show in a window that is
// not Ray, so they are dropped instead of arriving as empty rows.
function ray_silent(string $type): bool
{
    static $silent = [
        'clear_all' => 1, 'color' => 1, 'confetti' => 1, 'create_lock' => 1,
        'expand' => 1, 'hide' => 1, 'hide_app' => 1, 'label' => 1,
        'new_screen' => 1, 'remove' => 1, 'screen_color' => 1, 'separator' => 1,
        'show_app' => 1, 'size' => 1,
    ];
    return isset($silent[$type]);
}

// ray reports the payloads of one ray() call as dumps. Every call funnels into
// the one method this seam observes, whatever built it, so a plain ray($user)
// and a ray()->table() both arrive here; the payload has already been converted
// for the Ray app by the time it does, so it is unwrapped from that form rather
// than rendered. A plain call is labelled `ray` and everything else by the kind
// of payload it is.
function ray(array $args): void
{
    $payloads = isset($args[1]) ? $args[1] : null;
    if (!is_array($payloads)) {
        $payloads = [$payloads];
    }
    foreach ($payloads as $payload) {
        $type = ray_type($payload);
        if ($type === '' || ray_silent($type)) {
            continue;
        }
        send_text(ray_content_text($payload), $type === 'log' ? 'ray' : 'ray:' . $type);
    }
}

// ray_type reads a payload's type, from the object or from the array form a
// payload turns into on the wire.
function ray_type($payload): string
{
    if (is_object($payload) && method_exists($payload, 'getType')) {
        return (string) $payload->getType();
    }
    if (is_array($payload) && isset($payload['type'])) {
        return (string) $payload['type'];
    }
    return '';
}

// ray_content_text renders a payload's content as the lines the dumps lens
// shows. Meta is the package's own bookkeeping (versions, clipboard copies) and
// is dropped; a single unnamed value is its own text, and anything else is
// listed by the name the payload gave it.
function ray_content_text($payload): string
{
    $content = [];
    if (is_object($payload) && method_exists($payload, 'getContent')) {
        $content = $payload->getContent();
    } elseif (is_array($payload) && isset($payload['content'])) {
        $content = $payload['content'];
    }
    if (!is_array($content)) {
        $content = [$content];
    }
    unset($content['meta']);
    // A payload keeps what it is showing under 'values' and its own settings
    // beside it, so the values are lifted out and listed first.
    $values = [];
    if (isset($content['values']) && is_array($content['values'])) {
        $values = $content['values'];
        unset($content['values']);
    }
    $lines = [];
    foreach (array_merge($values, $content) as $key => $value) {
        if ($value === null || $value === '' || $value === []) {
            continue;
        }
        // A rendered value ends in its own newline, which between the lines of
        // a listed payload reads as a blank row.
        $text = rtrim(is_string($value) ? dump_html_to_text($value) : render_var($value));
        $lines[] = is_int($key) ? $text : $key . ': ' . $text;
    }
    return implode("\n", $lines);
}

// dump_html_to_text turns the HTML a package rendered a value into back into
// text. Ray converts every non-scalar argument with Symfony's HtmlDumper and
// escapes every plain one before either leaves the process, and neither reads
// as anything in a terminal or a text lens, so the markup is taken back off.
// A value carrying neither is returned as it came, since a string a developer
// dumped may well contain an ampersand it is meant to keep.
function dump_html_to_text(string $html): string
{
    $markup = strpos($html, '<') !== false;
    if (!$markup && strpos($html, '&') === false) {
        return $html;
    }
    $out = $html;
    if ($markup) {
        $out = preg_replace('~<(script|style)\b[^>]*>.*?</\1>~is', '', $out);
        $out = preg_replace('~<br\s*/?>~i', "\n", (string) $out);
        $out = strip_tags((string) $out);
    }
    $out = html_entity_decode((string) $out, \ENT_QUOTES, 'UTF-8');
    return trim(str_replace("\xc2\xa0", ' ', $out));
}

// sentry_event reports one event on its way to Sentry. The throwable is handed
// in the hint rather than on the event, capturing an exception building an
// empty event and letting the pipeline attach the frames later, so the hint is
// read first, the event's own exceptions second, and a captured message last.
function sentry_event(array $args, string $source = ''): void
{
    $event = isset($args[1]) ? $args[1] : null;
    $hint = isset($args[2]) ? $args[2] : null;
    $level = sentry_level($event);
    if (is_object($hint) && isset($hint->exception) && $hint->exception instanceof \Throwable) {
        throwable_event($hint->exception, $level, $source);
        return;
    }
    $thrown = sentry_exception_bag($event);
    if ($thrown) {
        emit('exception', with_source(array_merge($thrown, ['level' => $level]), $source));
        return;
    }
    $message = is_object($event) && method_exists($event, 'getMessage') ? $event->getMessage() : null;
    if (is_string($message) && $message !== '') {
        emit('exception', with_source(['type' => 'message', 'message' => $message, 'level' => $level], $source));
    }
}

// throwable_event reports one throwable with its own origin: the frames it was
// thrown from rather than the ones that reported it, resolved by the same rule
// the collector resolves a caller with, so the line named is the developer's.
function throwable_event(\Throwable $t, string $level, string $source = ''): void
{
    $frames = [['file' => $t->getFile(), 'line' => $t->getLine(), 'func' => '']];
    foreach ($t->getTrace() as $f) {
        if (!isset($f['file'])) {
            continue;
        }
        $func = (isset($f['class']) ? $f['class'] . (isset($f['type']) ? $f['type'] : '::') : '') . (isset($f['function']) ? $f['function'] : '');
        $frames[] = ['file' => $f['file'], 'line' => isset($f['line']) ? $f['line'] : 0, 'func' => $func];
    }
    $src = null;
    foreach ($frames as $f) {
        if ($f['file'] !== '' && !is_dependency($f['file'])) {
            $src = ['file' => $f['file'], 'line' => $f['line']];
            break;
        }
    }
    if ($src === null) {
        $src = ['file' => $frames[0]['file'], 'line' => $frames[0]['line']];
    }
    $data = ['type' => get_class($t), 'message' => $t->getMessage(), 'level' => $level];
    $previous = $t->getPrevious();
    if ($previous instanceof \Throwable) {
        $data['previous'] = get_class($previous) . ': ' . $previous->getMessage();
    }
    emit_with('exception', with_source($data, $source), $src, $frames);
}

// with_source names the reporter an event was taken from, which the store's
// seam declares. An app running one reporter sees the same word on every row,
// and one running two can tell which saw what.
function with_source(array $data, string $source): array
{
    if ($source !== '') {
        $data['source'] = $source;
    }
    return $data;
}

// sentry_level reads the severity off an event, defaulting to the one Sentry
// itself defaults to. The level is an object that renders as its own name.
function sentry_level($event): string
{
    if (!is_object($event) || !method_exists($event, 'getLevel')) {
        return 'error';
    }
    $level = $event->getLevel();
    if ($level === null) {
        return 'error';
    }
    return strtolower((string) $level);
}

// sentry_exception_bag reads the first exception off an event that was built
// with one already attached, which is how an event reaches the client when the
// app assembled it itself rather than handing over a throwable.
function sentry_exception_bag($event): array
{
    if (!is_object($event) || !method_exists($event, 'getExceptions')) {
        return [];
    }
    foreach ($event->getExceptions() as $bag) {
        if (!is_object($bag) || !method_exists($bag, 'getType')) {
            continue;
        }
        return [
            'type'    => (string) $bag->getType(),
            'message' => method_exists($bag, 'getValue') ? (string) $bag->getValue() : '',
        ];
    }
    return [];
}

// http reports a request by method and url alone. Below PHP 8.2, where the
// curl seam cannot fire, the extension calls it from Symfony HttpClient.
function http($method, $url): void
{
    $u = is_string($url) ? $url : '';
    if ($u === '') {
        return;
    }
    emit('http', ['method' => is_string($method) ? $method : '', 'url' => $u]);
}

// HTTP_BODY_CAP is how much of a request or response body an http row keeps.
const HTTP_BODY_CAP = 16384;

// curl_state holds what the client told each curl handle, keyed by the handle
// so it goes away with it.
function curl_state(): \WeakMap
{
    static $map = null;
    if ($map === null) {
        $map = new \WeakMap();
    }
    return $map;
}

// curl_installing is set while the collector sets its own options, so the
// setopt seam does not record them as the client's.
function curl_installing(?bool $on = null): bool
{
    static $installing = false;
    if ($on !== null) {
        $installing = $on;
    }
    return $installing;
}

// curl_opt records the options the collector needs from a curl_setopt call.
function curl_opt($ch, $opt, $value): void
{
    if (curl_installing() || !is_object($ch)) {
        return;
    }
    $map = curl_state();
    $st = $map[$ch] ?? [];
    switch ($opt) {
        case \CURLOPT_POSTFIELDS:
            $st['post'] = $value;
            break;
        // The last write mode set wins, so a later RETURNTRANSFER or FILE
        // means the client no longer reads the body through its callback.
        case \CURLOPT_WRITEFUNCTION:
            $st['write'] = $value;
            break;
        case \CURLOPT_RETURNTRANSFER:
        case \CURLOPT_FILE:
            $st['write'] = null;
            break;
        case \CURLOPT_HEADERFUNCTION:
            $st['header'] = $value;
            break;
        case \CURLOPT_WRITEHEADER:
            $st['header'] = false;
            break;
        default:
            return;
    }
    $map[$ch] = $st;
}

function curl_opts($ch, $opts): void
{
    foreach (is_array($opts) ? $opts : [] as $opt => $value) {
        curl_opt($ch, $opt, $value);
    }
}

// curl_forget drops a handle's options when curl_reset clears them, so the
// next request on it is not reported with the last one's body.
function curl_forget($ch): void
{
    if (is_object($ch)) {
        unset(curl_state()[$ch]);
    }
}

function curl_copied($from, $to): void
{
    if (is_object($from) && is_object($to) && isset(curl_state()[$from])) {
        curl_state()[$to] = curl_state()[$from];
    }
}

// curl_begin keeps the request headers and puts a recorder in front of the
// client's callbacks, which still get every byte. Only a body callback the
// client set is wrapped, since installing one would break RETURNTRANSFER.
function curl_begin($ch): void
{
    if (!is_object($ch)) {
        return;
    }
    $map = curl_state();
    $st = $map[$ch] ?? [];
    $st['resp_headers'] = [];
    $st['resp_body'] = '';
    $map[$ch] = $st;
    curl_installing(true);
    try {
        \curl_setopt($ch, \CURLINFO_HEADER_OUT, true);
        $header = $st['header'] ?? null;
        if ($header !== false) {
            \curl_setopt($ch, \CURLOPT_HEADERFUNCTION, static function ($h, $line) use ($header) {
                curl_record_header($h, $line);
                return is_callable($header) ? $header($h, $line) : strlen($line);
            });
        }
        $write = $st['write'] ?? null;
        if (is_callable($write)) {
            \curl_setopt($ch, \CURLOPT_WRITEFUNCTION, static function ($h, $data) use ($write) {
                curl_record_body($h, $data);
                return $write($h, $data);
            });
        }
    } catch (\Throwable $_) {
    } finally {
        curl_installing(false);
    }
}

function curl_record_header($ch, $line): void
{
    $map = curl_state();
    $st = $map[$ch] ?? [];
    $line = rtrim((string) $line, "\r\n");
    // Each response after a redirect or a 100 Continue starts with its own
    // status line; only the last response's headers belong to the row.
    if (strncmp($line, 'HTTP/', 5) === 0) {
        $st['resp_headers'] = [];
    } elseif ($line !== '') {
        $st['resp_headers'][] = $line;
    }
    $map[$ch] = $st;
}

function curl_record_body($ch, $data): void
{
    $map = curl_state();
    $st = $map[$ch] ?? [];
    $have = strlen($st['resp_body'] ?? '');
    // One byte past the cap is kept so the row can say it was cut.
    if ($have <= HTTP_BODY_CAP) {
        $st['resp_body'] = ($st['resp_body'] ?? '') . substr((string) $data, 0, HTTP_BODY_CAP + 1 - $have);
        $map[$ch] = $st;
    }
}

// curl reports one finished curl transfer, whichever library ran it: Guzzle,
// Laravel's Http client, Symfony's CurlHttpClient and SDKs like Stripe's all
// end in curl, so this one seam covers them all.
function curl($ch, ?int $errno = null, $result = null): void
{
    try {
        $info = curl_getinfo($ch);
        // curl also reads files and ftp; only http(s) is an outgoing request.
        if (!is_array($info) || !preg_match('#^https?://#i', (string) ($info['url'] ?? ''))) {
            return;
        }
        $st = curl_state()[$ch] ?? [];
        $errno = $errno ?? curl_errno($ch);
        // CURLINFO_EFFECTIVE_METHOD only exists on PHP 8.3+; older ones leave the row url-only.
        $method = defined('CURLINFO_EFFECTIVE_METHOD') ? (string) curl_getinfo($ch, \CURLINFO_EFFECTIVE_METHOD) : '';
        $data = [
            'method'  => $method,
            'url'     => (string) $info['url'],
            'status'  => (int) ($info['http_code'] ?? 0),
            'time_ms' => round((float) ($info['total_time'] ?? 0) * 1000, 2),
        ];
        if ($errno !== 0) {
            $data['failed'] = true;
        }
        $sent = curl_getinfo($ch, \CURLINFO_HEADER_OUT);
        $data['request'] = http_detail(is_string($sent) ? array_slice(explode("\r\n", trim($sent)), 1) : [], post_body($st['post'] ?? null));
        // A multi transfer read through RETURNTRANSFER holds its body on the handle.
        if ($result === null && !is_callable($st['write'] ?? null)) {
            $result = curl_multi_getcontent($ch);
        }
        $data['response'] = http_detail($st['resp_headers'] ?? [], is_string($result) ? $result : ($st['resp_body'] ?? ''));
        emit('http', $data);
    } catch (\Throwable $_) {
    }
}

// curl_multi_done reports the transfer a curl_multi_info_read() call returned.
// Every multi client reads its finished handles through it, so each transfer is
// reported once, with the result code the multi handle recorded for it.
function curl_multi_done($msg): void
{
    if (!is_array($msg) || !isset($msg['handle'])) {
        return;
    }
    curl($msg['handle'], (int) ($msg['result'] ?? 0));
}

// stream reports a file_get_contents() or fopen() of an http(s) url, which is
// how PHP fetches without curl and what Symfony's NativeHttpClient runs on.
function stream($url, $context, $result): void
{
    if (!is_string($url) || !preg_match('#^https?://#i', $url)) {
        return;
    }
    $method = 'GET';
    $sent = [];
    $content = null;
    // PHP falls back to the default context when the caller passes none.
    if (!is_resource($context)) {
        $context = stream_context_get_default();
    }
    if (is_resource($context)) {
        $opts = stream_context_get_options($context);
        $http = $opts['http'] ?? $opts['https'] ?? [];
        $method = strtoupper((string) ($http['method'] ?? 'GET'));
        $header = $http['header'] ?? [];
        $sent = array_values(array_filter(is_array($header) ? $header : explode("\r\n", (string) $header), 'strlen'));
        $content = $http['content'] ?? null;
    }
    $headers = null;
    if (is_resource($result)) {
        $meta = stream_get_meta_data($result);
        $headers = $meta['wrapper_data'] ?? null;
    } elseif (function_exists('http_get_last_response_headers')) {
        $headers = http_get_last_response_headers();
    }
    $status = 0;
    $received = [];
    // A redirect leaves every hop's headers in the list; the last hop is the answer.
    foreach (is_array($headers) ? $headers : [] as $h) {
        if (!is_string($h)) {
            continue;
        }
        if (preg_match('#^HTTP/\S+\s+(\d{3})#', $h, $m)) {
            $status = (int) $m[1];
            $received = [];
        } else {
            $received[] = $h;
        }
    }
    $data = ['method' => $method, 'url' => $url, 'status' => $status];
    if ($result === false) {
        $data['failed'] = true;
    }
    $data['request'] = http_detail($sent, is_string($content) ? $content : '');
    $data['response'] = http_detail($received, is_string($result) ? $result : '');
    emit('http', $data);
}

// post_body renders CURLOPT_POSTFIELDS, which is a string or, for multipart,
// an array whose files show by name.
function post_body($post): string
{
    if (!is_array($post)) {
        return is_string($post) ? $post : '';
    }
    $parts = [];
    foreach ($post as $k => $v) {
        $parts[] = $k . '=' . ($v instanceof \CURLFile ? '@' . basename($v->getFilename()) : (is_scalar($v) ? (string) $v : ''));
    }
    return implode('&', $parts);
}

// http_detail is one half of an http row: its headers and as much of its body
// as the cap allows, with credentials masked. The debug buffer is saved to
// disk, so a secret must never reach it.
function http_detail(array $headers, string $body): array
{
    $d = ['headers' => array_map(__NAMESPACE__ . '\\mask_header', $headers)];
    if ($body === '') {
        return $d;
    }
    // Masked before the cut, so a secret the cap splits is hidden whole, and
    // the cut is judged first, since masking can shorten a body past the cap.
    $cut = strlen($body) > HTTP_BODY_CAP;
    $body = mask_body($body);
    if ($cut) {
        $body = substr($body, 0, HTTP_BODY_CAP);
        $d['truncated'] = true;
    }
    // The cap can split a multibyte character; drop its leftover bytes.
    for ($i = 0; $i < 3 && !preg_match('//u', $body); $i++) {
        $body = substr($body, 0, -1);
    }
    $d['body'] = preg_match('//u', $body) ? $body : sprintf('(binary, %d bytes)', strlen($body));
    return $d;
}

function mask_header(string $line): string
{
    $p = strpos($line, ':');
    if ($p === false) {
        return $line;
    }
    $name = trim(substr($line, 0, $p));
    if (!preg_match('/^(authorization|proxy-authorization|cookie|set-cookie)$|token|secret|api[-_]?key|password/i', $name)) {
        return $line;
    }
    // The scheme stays so a wrong-key 401 still reads as a Bearer or Basic one.
    if (preg_match('/^\s*(Bearer|Basic|Token|Digest)\s/i', substr($line, $p + 1), $m)) {
        return $name . ': ' . $m[1] . ' ••••';
    }
    return $name . ': ••••';
}

// mask_body masks credential values in a JSON or form body. It works on text
// rather than a parse, so a body recorded short, its last string unclosed, is
// still masked.
function mask_body(string $body): string
{
    $key = '[\\w.\\[\\]-]*(?:pass|secret|token|api[-_]?key)[\\w.\\[\\]-]*';
    $body = preg_replace('/("' . $key . '"\s*:\s*)"(?:[^"\\\\]|\\\\.)*(?:"|$)/i', '$1"••••"', $body) ?? $body;
    return preg_replace('/(^|&)(' . $key . ')=[^&]*/i', '$1$2=••••', $body) ?? $body;
}
