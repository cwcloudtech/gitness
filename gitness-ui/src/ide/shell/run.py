# What runs before the scripts of the terminal, in python.worker.ts. It leaves nothing in their names.
import asyncio
import builtins
import code
import os
import runpy
import sys
import time
import types
from _sitebuiltins import Quitter
from asyncio import events


class Selector:
    """There is no socket here: a loop only waits for its timers."""

    def select(self, timeout):
        time.sleep(0.05 if timeout is None else max(timeout, 0))
        return []


class Loop(asyncio.BaseEventLoop):
    def __init__(self):
        super().__init__()
        self._selector = Selector()

    def _process_events(self, found):
        pass

    def _write_to_self(self):
        pass


class Policy(events._BaseDefaultEventLoopPolicy):
    _loop_factory = Loop


events._set_running_loop(None)
events._set_event_loop_policy(Policy())
builtins.exit = Quitter("exit", "Ctrl+D")
builtins.quit = Quitter("quit", "Ctrl+D")
sys.dont_write_bytecode = True

main = types.ModuleType("__main__")
main.__builtins__ = builtins
sys.modules["__main__"] = main


def finish(error):
    """The exit code of what has raised this."""
    result = 0
    if isinstance(error, SystemExit):
        if isinstance(error.code, int):
            result = error.code
        elif error.code is not None:
            print(error.code, file=sys.stderr)
            result = 1
    elif error is not None:
        result = 1
        # Without the frame of this file.
        trace = error.__traceback__ and error.__traceback__.tb_next
        sys.last_exc = error
        sys.excepthook(type(error), error.with_traceback(trace), trace)
    return result


def end(result):
    import atexit

    atexit._run_exitfuncs()
    for stream in (sys.stdout, sys.stderr):
        try:
            stream.flush()
        except Exception:
            pass
    return result & 255


def run(kind, what, argv):
    sys.argv = argv
    try:
        if kind == "module":
            sys.path.insert(0, os.getcwd())
            runpy._run_module_as_main(what)
        elif kind == "file":
            with open(what, "rb") as file:
                source = file.read()
            sys.path.insert(0, os.path.dirname(os.path.abspath(what)))
            main.__file__ = what
            exec(compile(source, what, "exec", dont_inherit=True), main.__dict__)
        else:
            sys.path.insert(0, "")
            exec(compile(what, "<string>" if kind == "code" else "<stdin>", "exec", dont_inherit=True), main.__dict__)
    except BaseException as error:
        if kind == "module" and not isinstance(error, SystemExit):
            # The frames of runpy, which come first.
            while error.__traceback__.tb_next and error.__traceback__.tb_next.tb_frame.f_code.co_filename.startswith("<frozen runpy"):
                error.__traceback__ = error.__traceback__.tb_next
        return end(finish(error))
    return end(0)


console = None


def talk(line=None):
    """Runs a line of the interactive mode: the next prompt, or the exit code."""
    global console
    if console is None:
        sys.argv = [""]
        sys.path.insert(0, "")
        console = code.InteractiveConsole(main.__dict__, "<stdin>")
        return ">>> "
    try:
        more = line is not None and console.push(line)
    except SystemExit as error:
        return end(finish(error))
    if line is None:
        console.resetbuffer()
    sys.stdout.flush()
    return "... " if more else ">>> "
