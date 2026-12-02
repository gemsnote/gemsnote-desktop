#!/usr/bin/env python3
"""Opt-in Linux Wails/WebKit UI acceptance against test-ai.py's owned fixture.

Requires portable Xvfb/xdotool, system AT-SPI introspection and a production
binary. Uses a private D-Bus/X display and temporary XDG/cache directories.
No API response, Wails binding, editor, SQLite or provider stream is mocked.
"""
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import sqlite3
import subprocess
import sys
import tempfile
import time
import urllib.parse
import urllib.request


def main():
    if os.environ.get("GEMSNOTE_AI_E2E") != "1":
        raise SystemExit("Requires the disposable AI fixture")
    manifest = json.loads(Path(os.environ["GEMSNOTE_AI_LIVE_MANIFEST"]).read_text())
    base = urllib.parse.urlparse(manifest["Base"])
    if base.scheme != "http" or base.hostname != "127.0.0.1" or not re.fullmatch(r"[a-f0-9]{24}", manifest["NoteID"]) or not manifest["Title"].startswith("NATIVE_AI_") or not re.fullmatch(r"ai-native-[a-f0-9]{8}",manifest["Username"]) or manifest["Password"] != "fixture-password":
        raise SystemExit("Refusing a non-isolated native fixture")
    binary = Path(os.environ["GEMSNOTE_AI_NATIVE_BINARY"]).resolve()
    tools = Path(os.environ["GEMSNOTE_AI_NATIVE_TOOLS"]).resolve()
    if not binary.is_file() or not (tools/"Xvfb").is_file() or not (tools/"xdotool").is_file():
        raise SystemExit("Requires an explicit production binary and Xvfb/xdotool directory")
    if "--child" not in sys.argv:
        with tempfile.TemporaryDirectory(prefix="gemsnote-ai-native-") as directory:
            root = Path(directory)
            env = dict(os.environ, GDK_BACKEND="x11", LIBGL_ALWAYS_SOFTWARE="1", XDG_CONFIG_HOME=str(root/"config"),
                       XDG_DATA_HOME=str(root/"data"), XDG_CACHE_HOME=str(root/"cache"), XDG_RUNTIME_DIR=str(root/"runtime"))
            for name in ("config","data","cache","runtime"):
                (root/name).mkdir(mode=0o700)
            subprocess.run(["dbus-run-session","--",sys.executable,__file__,"--child",directory],env=env,check=True)
        return
    root = Path(sys.argv[-1])
    display = ":"+str(secrets.randbelow(2000)+500)
    auth = root/"xauth"
    auth.touch(mode=0o600)
    subprocess.run(["xauth","-f",str(auth),"add",display,"MIT-MAGIC-COOKIE-1",secrets.token_hex(16)],check=True)
    env = dict(os.environ, DISPLAY=display, XAUTHORITY=str(auth))
    os.environ.update(env)
    log = open(root/"native.log","w+")
    xvfb = subprocess.Popen([str(tools/"Xvfb"),display,"-screen","0","1600x1100x24","-nolisten","tcp","-auth",str(auth)],env=env,stdout=log,stderr=log)
    app = None
    try:
        def wait(action,timeout=45):
            deadline=time.monotonic()+timeout
            while time.monotonic()<deadline:
                if app is not None and app.poll() is not None:
                    raise AssertionError("Native application exited unexpectedly")
                value=action()
                if value:return value
                time.sleep(.12)
            raise AssertionError("Native UI timed out")
        wait(lambda:subprocess.run([str(tools/"xdotool"),"getdisplaygeometry"],env=env,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL).returncode==0,10)
        subprocess.run(["gdbus","call","--session","--dest","org.a11y.Bus","--object-path","/org/a11y/bus","--method","org.freedesktop.DBus.Properties.Set","org.a11y.Status","IsEnabled","<true>"],env=env,check=True,stdout=log,stderr=log)
        import gi
        gi.require_version("Atspi","2.0")
        from gi.repository import Atspi, GLib
        app=subprocess.Popen([str(binary)],env=env,stdout=log,stderr=log)
        def nodes():
            context=GLib.MainContext.default()
            while context.pending():context.iteration(False)
            result=[]
            def visit(node,depth=0):
                if node is None or depth>28 or len(result)>4500:return
                try:
                    result.append(node)
                    for index in range(min(120,node.get_child_count())):
                        visit(node.get_child_at_index(index),depth+1)
                except Exception:
                    return
            visit(Atspi.get_desktop(0))
            return result
        def find(names,roles=None,contains=False):
            for node in nodes():
                try:
                    name=node.get_name()
                    match=any(part in name for part in names) if contains else name in names
                    if match and (roles is None or node.get_role_name() in roles):return node
                    if roles is None:
                        try:
                            text=node.get_text_iface()
                            value=text.get_text(0,text.get_character_count()) if text is not None else ""
                            if any(part in value for part in names) if contains else value in names:return node
                        except Exception:pass
                except Exception:pass
            return None
        def click(node):
            action=node.get_action_iface()
            assert action is not None and action.get_n_actions()>0,"Native element has no action"
            assert action.do_action(0),"Native click failed"
        def type_text(node,text):
            component=node.get_component_iface()
            assert component is not None
            rect=component.get_extents(Atspi.CoordType.SCREEN)
            assert rect.width>0 and rect.height>0
            subprocess.run([str(tools/"xdotool"),"mousemove",str(rect.x+rect.width//2),str(rect.y+rect.height//2),"click","1","key","ctrl+a","type","--clearmodifiers","--delay","1",text],env=env,check=True,stdout=log,stderr=log)
        def button(names):return wait(lambda:find(names,{"push button","button"}))
        def api(path,body=None):
            req=urllib.request.Request(manifest["Base"]+path,data=None if body is None else json.dumps(body).encode(),headers={"Authorization":"Bearer "+manifest["Token"],"Content-Type":"application/json"})
            with urllib.request.build_opener(urllib.request.ProxyHandler({})).open(req,timeout=15) as response:return json.load(response)
        def document():return api("/api2/document",{"noteId":manifest["NoteID"]})
        initial=document()
        assert initial["Content"]=="# Native original"
        server=wait(lambda:find({"Server","服务器"},{"entry"},True))
        type_text(server,manifest["Base"])
        type_text(wait(lambda:find({"Email or username","邮箱或用户名"},{"entry"})),manifest["Username"])
        type_text(wait(lambda:find({"Password","密码"},{"password text","entry"})),manifest["Password"])
        click(button({"Sign in","登录"}))
        print("AI native: real login submitted",flush=True)
        # An empty cache runs the normal initial resync via real Wails bindings.
        note=wait(lambda:find({manifest["Title"]},{"push button","button","toggle button"},True),90)
        click(note)
        print("AI native: initial sync finished and fixture note opened",flush=True)
        click(button({"AI assistant","AI 助手"}))
        prompt=wait(lambda:find({"Message to AI","给 AI 的消息"},{"entry","text"}))
        type_text(prompt,"NATIVE_STREAM_FIXTURE")
        subprocess.run([str(tools/"xdotool"),"key","Return"],env=env,check=True,stdout=log,stderr=log)
        print("AI native: AI request submitted through the actual webview",flush=True)
        wait(lambda:find({"Accept and save","接受并保存"},{"push button","button"}))
        assert document()["Content"]==initial["Content"],"Native proposal wrote without confirmation"
        click(button({"Accept and save","接受并保存"}))
        wait(lambda:find({"Harness completed"}))
        cache=root/"config/gemsnote/gemsnote.db"
        assert cache.is_file()
        def local_note():
            with sqlite3.connect("file:"+str(cache)+"?mode=ro",uri=True) as database:
                return database.execute("SELECT content,usn,is_dirty,content_is_dirty,block_external_media FROM notes WHERE server_note_id=?",(manifest["NoteID"],)).fetchone()
        local=wait(lambda:local_note())
        assert local[0]=="# AI HTTP body" and local[2:]==(1,1,1),"Native approval did not save a protected dirty note to SQLite"
        assert api("/api2/ai/sessions?noteId="+manifest["NoteID"])["Sessions"]==[],"Native assistant used the old server-task interface"
        click(button({"Sync now","立即同步"}))
        wait(lambda:document()["Content"]=="# AI HTTP body")
        wait(lambda:find({"AI HTTP body"},{"heading"}))
        result=document()
        assert result["Note"]["Usn"]>initial["Note"]["Usn"] and result["BlockExternalMedia"]
        local=wait(lambda:local_note() if local_note()[2:]==(0,0,1) else None)
        assert local and local[0]=="# AI HTTP body" and local[1]==result["Note"]["Usn"] and local[2:]==(0,0,1),"Native approval did not refresh the real SQLite cache"
        print("AI native Wails/WebKit: actual login, initial sync, new client harness/proxy, explicit approval, protected local save and explicit upload passed",flush=True)
    except BaseException:
        # Only seeded fixture data can be visible. Preserve a single screenshot,
        # never the SQLite credential cache or the private Xauthority file.
        target=tempfile.NamedTemporaryFile(prefix="gemsnote-ai-native-failure-",suffix=".png",delete=False)
        target.close()
        subprocess.run(["import","-window","root",target.name],env=env,stdout=log,stderr=log)
        print("Native fixture failure screenshot:",target.name,flush=True)
        print("Native child status:",app.poll() if app is not None else "not started",flush=True)
        try:
            current_sessions=api("/api2/ai/sessions?noteId="+manifest["NoteID"])["Sessions"]
            if current_sessions:
                runs=api("/api2/ai/sessions/"+current_sessions[0]["id"]+"/runs")["Runs"]
                if runs:print("Native fixture task:",{key:runs[0].get(key) for key in ("status","message","answer","error")},flush=True)
        except Exception:pass

        if app is not None:
            subprocess.run([str(tools/"xdotool"),"search","--pid",str(app.pid),"getwindowgeometry"],env=env,stdout=sys.stdout,stderr=log)
        try:
            for item in nodes()[:120]:print("Native accessible:",item.get_role_name(),repr(item.get_name()[:90]),flush=True)
        except Exception:pass

        log.flush();log.seek(0);print(log.read()[-3000:],flush=True)
        raise
    finally:
        if app is not None and app.poll() is None:
            app.terminate()
            try:app.wait(timeout=8)
            except subprocess.TimeoutExpired:app.kill();app.wait()
        xvfb.terminate();xvfb.wait(timeout=5);log.close()


if __name__=="__main__":main()
