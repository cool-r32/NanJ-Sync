package app

import (
	"fmt"
	"html/template"
	"strings"

	"github.com/romtenma/monasync/pkg/passwordpolicy"
)

const (
	errMsgUserLimitFull  = "満員やで。"
	errMsgUserLimitAdmin = "満員やで（上限 10 人や）"
	errMsgTermsRequired  = "先に重要事項を読んで同意してや"
)

// signupTermsText は登録画面の「重要事項」全文。
const signupTermsText = `【重要事項（登録前に必ず読んでや）】

1. サービスの性質と禁止事項
このサービスは、ChMate のお気に入り・既読位置の同期と、ブラウザでの閲覧・
書き込みを中継する個人運営のサーバーやで。法令に違反する行為、荒らし、
他人に迷惑をかける行為は禁止や。違反があった場合は、事前の連絡なく
書き込み停止やアカウント削除を行うことがあるで。

2. 登録時に記録・保持する情報
不正利用を防ぐため、招待コードの請求・確認・登録完了のときに
接続元の IP アドレスを記録しとるで。メールアドレスは、本人確認・
パスワード再設定・退会手続きの連絡にだけ使うで。

3. 書き込み権限と外部資格情報
新しく登録したアカウントは、初期状態では閲覧と同期だけ使えるで。
WebUI からの書き込みは、管理者が個別に有効化したアカウントだけが使える
仕組みや。なお、外部サービスの資格情報をこのサーバーのデータベースに
保存することはないで。

4. 書き込み時の IP アドレス記録について
WebUI から掲示板へ書き込むときは、このサーバーの IP アドレスで送信されるで。
問題が起きたときにどのアカウントの書き込みか追えるようにするため、
書き込み履歴には投稿時の利用者の IP アドレス等を記録しとるで。
※閲覧だけの読み込み履歴には、IP アドレスは記録せえへんで。

5. 退会後もログは残るで
自分で退会（アカウント削除）をした場合、ユーザー情報・お気に入り・
既読位置・設定は消えるで。ただし、退会前に記録された読み込み履歴・
書き込み履歴（書き込み時の IP アドレス等の記録を含む）や同期ログは、
不正利用対策のためサーバー側のログとして残るで。
退会しても投稿等の記録を消すことはできへんから、了承の上で登録してや。

6. 無保証・バックアップのお願い
このサービスは無保証や。予告なくメンテナンス・停止・終了することが
あるで。大事なデータは ChMate 側でもバックアップを取っておいてや。`

func passwordReasonMessage(reason passwordpolicy.Reason, missingLen int) string {
	switch reason {
	case passwordpolicy.ReasonEmpty:
		return errMsgPasswordEmpty
	case passwordpolicy.ReasonInvalidChar:
		return "半角の英数字と記号だけ使ってや（空白・全角文字は使えへんで）"
	case passwordpolicy.ReasonTooLong:
		return fmt.Sprintf("パスワードが長すぎるで（%d 文字までや）", passwordpolicy.MaxLength)
	case passwordpolicy.ReasonMatchesUsername:
		return "ユーザー名と同じパスワードは使えへんで"
	case passwordpolicy.ReasonMatchesEmail:
		return "メールアドレスの @ より前と同じパスワードは使えへんで"
	case passwordpolicy.ReasonBreached:
		return "漏洩パスワードに似すぎとるから使えへんで"
	case passwordpolicy.ReasonTooShort:
		return fmt.Sprintf("あと %d 文字足りてへんで", missingLen)
	case passwordpolicy.ReasonMissingUpper:
		return "大文字を入れてや"
	case passwordpolicy.ReasonMissingLower:
		return "小文字を入れてや"
	case passwordpolicy.ReasonMissingDigit:
		return "数字を入れてや"
	case passwordpolicy.ReasonMissingSymbol:
		return "半角記号を入れてや"
	default:
		return "もう少し強いパスワードにしてや"
	}
}

func passwordPolicyErrorMessage(res passwordpolicy.Result) string {
	if res.Allowed() {
		return ""
	}
	if len(res.Reasons) == 0 {
		return "強さが「強」のパスワードにしてや"
	}
	return passwordReasonMessage(res.Reasons[0], res.MissingLen)
}

func validateStrongPassword(username, email, password string) (string, bool) {
	if password == "" {
		return errMsgPasswordEmpty, false
	}
	res := passwordpolicy.Evaluate(password, username, email)
	if !res.Allowed() {
		return passwordPolicyErrorMessage(res), false
	}
	return "", true
}

func safeEmbeddedBreachedJSON() string {
	s := passwordpolicy.BreachedWordsJSON()
	replacer := strings.NewReplacer(
		"<", `\u003c`,
		">", `\u003e`,
		"&", `\u0026`,
		"\u2028", `\u2028`,
		"\u2029", `\u2029`,
	)
	return replacer.Replace(s)
}

const passwordMeterCSS = `
    .pw-meter {
      margin-top: 8px;
      max-width: 560px;
    }
    .pw-meter-track {
      width: 100%;
      height: 8px;
      background: var(--line);
      overflow: hidden;
    }
    .pw-meter-bar {
      height: 100%;
      width: 0;
      transition: width 120ms ease, background-color 120ms ease;
    }
    .pw-meter[data-level="weak"] .pw-meter-bar {
      width: 33%;
      background: #dc2626;
    }
    .pw-meter[data-level="medium"] .pw-meter-bar {
      width: 66%;
      background: #d97706;
    }
    .pw-meter[data-level="strong"] .pw-meter-bar {
      width: 100%;
      background: #16a34a;
    }
    .pw-meter-label {
      margin: 6px 0 0;
      font-size: 0.9rem;
      font-weight: 700;
      color: var(--ink);
    }
    .pw-meter[data-level="weak"] .pw-meter-label { color: #b91c1c; }
    .pw-meter[data-level="medium"] .pw-meter-label { color: #b45309; }
    .pw-meter[data-level="strong"] .pw-meter-label { color: #15803d; }
    .pw-meter-hint {
      margin: 4px 0 0;
      font-size: 0.88rem;
      color: var(--muted);
    }
    .pw-rules {
      margin: 8px 0 0;
      font-size: 0.88rem;
      color: var(--muted);
      line-height: 1.5;
      max-width: 560px;
      word-break: break-word;
    }
    button.save-button:disabled {
      opacity: 0.45;
      cursor: not-allowed;
    }
`

func passwordMeterJS() string {
	return `(() => {
      const BREACHED = new Set(` + safeEmbeddedBreachedJSON() + `);
      const MIN_LEN = 12;
      const MAX_LEN = 128;
      const MIN_STEM = 4;

      const isLower = (c) => c >= 97 && c <= 122;
      const isUpper = (c) => c >= 65 && c <= 90;
      const isDigit = (c) => c >= 48 && c <= 57;
      const isPrintable = (c) => c >= 0x21 && c <= 0x7e;

      const stripEdgeNonAlpha = (s) => {
        let start = 0;
        while (start < s.length && !isLower(s.charCodeAt(start))) { start++; }
        let end = s.length;
        while (end > start && !isLower(s.charCodeAt(end - 1))) { end--; }
        return s.slice(start, end);
      };

      const leetReverse = (s) => {
        let out = '';
        for (let i = 0; i < s.length; i++) {
          const ch = s[i];
          if (ch === '@') out += 'a';
          else if (ch === '0') out += 'o';
          else if (ch === '$') out += 's';
          else if (ch === '1') out += 'i';
          else if (ch === '3') out += 'e';
          else out += ch;
        }
        return out;
      };

      const isBreached = (pw) => {
        if (!pw) return false;
        const lower = pw.toLowerCase();
        if (BREACHED.has(lower)) return true;
        const edge = stripEdgeNonAlpha(lower);
        if (edge.length >= MIN_STEM && BREACHED.has(edge)) return true;
        const edgeLeet = leetReverse(edge);
        if (edgeLeet.length >= MIN_STEM && BREACHED.has(edgeLeet)) return true;
        const leetFull = leetReverse(lower);
        if (leetFull.length >= MIN_STEM && BREACHED.has(leetFull)) return true;
        const leetEdge = stripEdgeNonAlpha(leetFull);
        if (leetEdge.length >= MIN_STEM && BREACHED.has(leetEdge)) return true;
        return false;
      };

      const evaluate = (pw, username, email) => {
        if (!pw) {
          return { level: 'weak', msg: '12 文字以上、大文字・小文字・数字・半角記号を全部入れてや' };
        }
        let hasBlocker = false;
        let firstMsg = '';
        const note = (m) => { if (!firstMsg) firstMsg = m; };

        for (let i = 0; i < pw.length; i++) {
          if (!isPrintable(pw.charCodeAt(i))) {
            hasBlocker = true;
            note('半角の英数字と記号だけ使ってや（空白・全角文字は使えへんで）');
            break;
          }
        }
        if (pw.length > MAX_LEN) {
          hasBlocker = true;
          note('パスワードが長すぎるで（128 文字までや）');
        }
        const lower = pw.toLowerCase();
        const u = (username || '').trim();
        if (u && lower === u.toLowerCase()) {
          hasBlocker = true;
          note('ユーザー名と同じパスワードは使えへんで');
        }
        const e = (email || '').trim();
        if (e) {
          const at = e.lastIndexOf('@');
          if (at > 0 && lower === e.slice(0, at).toLowerCase()) {
            hasBlocker = true;
            note('メールアドレスの @ より前と同じパスワードは使えへんで');
          }
        }
        if (!hasBlocker && isBreached(pw)) {
          hasBlocker = true;
          note('漏洩パスワードに似すぎとるから使えへんで');
        }

        let hasUpper = false, hasLower = false, hasDigit = false, hasSymbol = false;
        for (let i = 0; i < pw.length; i++) {
          const c = pw.charCodeAt(i);
          if (isUpper(c)) hasUpper = true;
          else if (isLower(c)) hasLower = true;
          else if (isDigit(c)) hasDigit = true;
          else if (isPrintable(c)) hasSymbol = true;
        }
        if (pw.length < MIN_LEN) note('あと ' + (MIN_LEN - pw.length) + ' 文字足りてへんで');
        let classes = 0;
        if (hasUpper) classes++; else note('大文字を入れてや');
        if (hasLower) classes++; else note('小文字を入れてや');
        if (hasDigit) classes++; else note('数字を入れてや');
        if (hasSymbol) classes++; else note('半角記号を入れてや');

        let level = 'weak';
        if (!hasBlocker) {
          if (pw.length >= MIN_LEN && classes === 4) level = 'strong';
          else if ((pw.length >= 8 && classes >= 3) || pw.length >= MIN_LEN) level = 'medium';
        }
        if (level === 'strong') return { level: 'strong', msg: 'ええ感じや、これで登録できるで' };
        return { level, msg: firstMsg || 'もう少し強いパスワードにしてや' };
      };

      const labelMap = { weak: '強度: 弱', medium: '強度: 中', strong: '強度: 強' };

      document.querySelectorAll('[data-pw-meter]').forEach((meter) => {
        const inputId = meter.getAttribute('data-pw-input');
        const pwInput = inputId ? document.getElementById(inputId) : null;
        if (!pwInput) return;
        const form = pwInput.closest('form');
        const submit = form ? form.querySelector('button[type="submit"]') : null;
        const label = meter.querySelector('.pw-meter-label');
        const hint = meter.querySelector('.pw-meter-hint');
        const staticUser = meter.getAttribute('data-pw-username') || '';
        const staticEmail = meter.getAttribute('data-pw-email') || '';
        const emailInputId = meter.getAttribute('data-pw-email-input') || '';
        const emailInput = emailInputId ? document.getElementById(emailInputId) : null;

        const update = () => {
          const email = emailInput ? emailInput.value : staticEmail;
          const res = evaluate(pwInput.value, staticUser, email);
          meter.setAttribute('data-level', res.level);
          if (label) label.textContent = labelMap[res.level];
          if (hint) hint.textContent = res.msg;
          if (submit) submit.disabled = res.level !== 'strong';
        };
        pwInput.addEventListener('input', update);
        pwInput.addEventListener('change', update);
        if (emailInput) {
          emailInput.addEventListener('input', update);
          emailInput.addEventListener('change', update);
        }
        update();
      });
    })();`
}

func buildAuthFlowWithMeterTemplate(raw string) *template.Template {
	tmpl := buildAuthFlowTemplate(raw)
	tmpl = replaceOnceOrPanic(tmpl, "/*__PW_METER_CSS__*/", passwordMeterCSS)
	tmpl = replaceOnceOrPanic(tmpl, "/*__PW_METER_JS__*/", passwordMeterJS())
	return template.Must(template.New("auth-flow-meter").Parse(tmpl))
}
