package admin

import "net/http"

// LoginPage 是与管理台同源的独立登录页，无需构建前端即可随二进制发布。
// 支持多账号登录与新账号注册，全部资源内联，离线可用。
func LoginPage() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; form-action 'self'")
		_, _ = w.Write([]byte(loginPageHTML))
	}
}

const loginPageHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="dark">
<title>登录 · 小智管理台</title>
<style>
  :root { color-scheme: dark; }
  * { box-sizing: border-box; }
  html, body { height: 100%; margin: 0; }
  body {
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Microsoft YaHei", sans-serif;
    color: #e8f0f8;
    background: radial-gradient(circle at 15% 18%, #173e56 0, transparent 42%),
                radial-gradient(circle at 88% 82%, #16324b 0, transparent 46%),
                linear-gradient(145deg, #08131d 0%, #0b1c29 55%, #07121b 100%);
    display: flex; align-items: center; justify-content: center;
    padding: 24px;
  }
  body::before {
    content: ""; position: fixed; inset: 0; pointer-events: none; opacity: .28;
    background-image: linear-gradient(rgba(120,190,220,.08) 1px, transparent 1px),
                      linear-gradient(90deg, rgba(120,190,220,.08) 1px, transparent 1px);
    background-size: 44px 44px;
  }
  .card {
    position: relative; width: 100%; max-width: 420px;
    padding: 34px 36px 26px;
    border: 1px solid rgba(142, 195, 224, .18);
    border-radius: 18px;
    background: linear-gradient(160deg, rgba(19, 42, 58, .94), rgba(11, 25, 36, .96));
    box-shadow: 0 24px 70px rgba(0, 0, 0, .45), inset 0 1px 0 rgba(255, 255, 255, .04);
    backdrop-filter: blur(12px);
  }
  .brand { display: flex; align-items: center; gap: 13px; margin-bottom: 6px; }
  .mark {
    width: 44px; height: 44px; flex: none; border-radius: 12px;
    display: flex; align-items: center; justify-content: center;
    font-size: 20px; font-weight: 700; color: #eafcff;
    background: linear-gradient(145deg, #1989a8, #13546f);
    box-shadow: 0 8px 22px rgba(25, 137, 168, .28);
  }
  h1 { font-size: 21px; margin: 0; letter-spacing: .5px; font-weight: 650; }
  .sub { margin: 0 0 20px; font-size: 13px; color: #8ba9bb; line-height: 1.6; }
  .tabs { display: flex; gap: 6px; margin-bottom: 20px; padding: 4px; border-radius: 10px; background: rgba(5,15,23,.55); }
  .tabs button {
    flex: 1; height: 36px; border: 0; border-radius: 7px; cursor: pointer;
    font-size: 13px; color: #8ba9bb; background: transparent; transition: background .18s, color .18s;
  }
  .tabs button.active { color: #eafcff; background: linear-gradient(100deg, #1a6f8a, #175268); font-weight: 600; }
  label { display: block; font-size: 12px; color: #9ab6c7; margin: 0 0 8px; letter-spacing: .4px; }
  .field { position: relative; margin-bottom: 16px; }
  input[type=text], input[type=password] {
    width: 100%; height: 45px; padding: 0 14px;
    border: 1px solid rgba(142, 195, 224, .2); border-radius: 10px;
    background: rgba(5, 15, 23, .6); color: #e8f0f8; font-size: 14px;
    outline: none; transition: border-color .18s, box-shadow .18s;
  }
  input:focus { border-color: #2c9fc1; box-shadow: 0 0 0 3px rgba(44, 159, 193, .16); }
  .toggle {
    position: absolute; right: 10px; top: 8px; height: 29px; padding: 0 8px;
    border: 0; border-radius: 7px; background: transparent;
    color: #7fa5b9; font-size: 12px; cursor: pointer;
  }
  .toggle:hover { color: #cfe8f3; background: rgba(255, 255, 255, .05); }
  button.submit {
    width: 100%; height: 45px; margin-top: 4px;
    border: 0; border-radius: 10px; cursor: pointer;
    font-size: 14px; font-weight: 650; letter-spacing: 1px; color: #f2fcff;
    background: linear-gradient(100deg, #1a86a5, #176983);
    box-shadow: 0 10px 24px rgba(21, 105, 133, .28);
    transition: filter .18s, transform .1s;
  }
  button.submit:hover { filter: brightness(1.12); }
  button.submit:active { transform: translateY(1px); }
  button.submit:disabled { opacity: .6; cursor: wait; }
  .error { min-height: 18px; margin: 12px 0 0; font-size: 12px; color: #ff8f8f; }
  .foot {
    margin-top: 18px; padding-top: 16px;
    border-top: 1px solid rgba(142, 195, 224, .12);
    font-size: 11px; line-height: 1.7; color: #6f8d9e;
  }
  .dot { display: inline-block; width: 6px; height: 6px; border-radius: 50%; background: #3bb58a; margin-right: 7px; }
  @media (max-width: 480px) { .card { padding: 28px 22px 22px; } }
</style>
</head>
<body>
  <form class="card" id="authForm" autocomplete="on">
    <div class="brand">
      <div class="mark">智</div>
      <h1>小智管理台</h1>
    </div>
    <p class="sub">每个账号独立管理自己的设备、智能体与配置</p>

    <div class="tabs">
      <button type="button" id="tabLogin" class="active">登录</button>
      <button type="button" id="tabRegister">注册新账号</button>
    </div>

    <div class="field">
      <label for="username">账号</label>
      <input id="username" name="username" type="text" value="admin" autocomplete="username" spellcheck="false" required>
    </div>
    <div class="field">
      <label for="password">密码</label>
      <input id="password" name="password" type="password" autocomplete="current-password" placeholder="请输入密码" required>
      <button class="toggle" type="button" id="toggle">显示</button>
    </div>
    <div class="field" id="confirmField" style="display:none">
      <label for="confirm">确认密码</label>
      <input id="confirm" name="confirm" type="password" autocomplete="new-password" placeholder="再次输入密码">
    </div>
    <button class="submit" type="submit" id="submit">登 录</button>
    <p class="error" id="error" role="alert"></p>
    <div class="foot"><span class="dot"></span>本地服务验证 · 数据按账号隔离保存</div>
  </form>
<script>
(function () {
  var params = new URLSearchParams(location.search);
  var next = params.get('next') || '/';
  if (next.charAt(0) !== '/' || next.charAt(1) === '/' || next.indexOf('\\') !== -1 || next.indexOf('/login') === 0) next = '/';
  var form = document.getElementById('authForm');
  var user = document.getElementById('username');
  var pass = document.getElementById('password');
  var confirm = document.getElementById('confirm');
  var confirmField = document.getElementById('confirmField');
  var err = document.getElementById('error');
  var btn = document.getElementById('submit');
  var toggle = document.getElementById('toggle');
  var tabLogin = document.getElementById('tabLogin');
  var tabRegister = document.getElementById('tabRegister');
  var mode = 'login';

  function setMode(m) {
    mode = m;
    var reg = m === 'register';
    tabLogin.classList.toggle('active', !reg);
    tabRegister.classList.toggle('active', reg);
    confirmField.style.display = reg ? '' : 'none';
    btn.textContent = reg ? '注 册' : '登 录';
    pass.autocomplete = reg ? 'new-password' : 'current-password';
    err.textContent = '';
  }
  tabLogin.addEventListener('click', function () { setMode('login'); });
  tabRegister.addEventListener('click', function () { setMode('register'); });

  toggle.addEventListener('click', function () {
    var show = pass.type === 'password';
    pass.type = show ? 'text' : 'password';
    toggle.textContent = show ? '隐藏' : '显示';
    pass.focus();
  });

  form.addEventListener('submit', function (e) {
    e.preventDefault();
    err.textContent = '';
    var pw = pass.value;
    if (mode === 'register' && pw !== confirm.value) {
      err.textContent = '两次输入的密码不一致';
      return;
    }
    btn.disabled = true;
    btn.textContent = mode === 'register' ? '注册中...' : '登录中...';
    var endpoint = mode === 'register' ? '/api/admin/register' : '/api/admin/login';
    fetch(endpoint, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ username: user.value.trim(), password: pw })
    }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (data) {
        return { ok: r.ok, data: data };
      });
    }).then(function (res) {
      if (res.ok) {
        location.replace(next);
      } else {
        err.textContent = res.data.error || '操作失败，请重试';
        btn.disabled = false;
        setMode(mode);
        pass.select();
      }
    }).catch(function () {
      err.textContent = '无法连接服务，请稍后再试';
      btn.disabled = false;
      setMode(mode);
    });
  });
  if (user.value === 'admin') user.focus(); else pass.focus();
})();
</script>
</body>
</html>
`
