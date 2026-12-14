package auth

import (
	"amneziawg-web-ui/internal/i18n"
)

// loginText is the wording of the one page this package renders. It is not the
// panel's dictionary: a browser asking for /login has not loaded the panel yet,
// so the page's strings are carried here as well.
type loginText struct {
	// Lang is what the page declares in <html lang="...">.
	Lang     string
	Username string
	Password string
	// Code labels the second factor's field. It is only drawn when a secret
	// is configured.
	Code   string
	SignIn string
	// Intro is the card's one-line description, under the product name.
	Intro string
	// Theme labels the top bar's light/dark switch.
	Theme string
	Error string
	// ErrorCode is the failure message when a second factor is configured:
	// the panel does not say which of the two halves was wrong.
	ErrorCode string
	// TooMany is what a blocked address is shown instead: the limit is not a
	// wrong password, and telling somebody their password is wrong when it is
	// not sends them looking for a problem that does not exist.
	TooMany string
}

// loginTexts is every language the panel is translated into, keyed by the tag
// picked below. The keys match the file names in web-ui/translation, except
// that Traditional Chinese is "zh-TW" for the same reason the file is - see
// the comment on TestTranslationsPickTheMatchingLanguage in web-ui.
var loginTexts = map[string]loginText{
	"en": {
		Lang: "en", Username: "Username", Password: "Password", Code: "Authentication code", SignIn: "Sign in",
		Intro: "Sign in to manage the servers.", Theme: "Toggle theme",
		Error:     "Incorrect username or password.",
		ErrorCode: "Incorrect username, password or authentication code.",
		TooMany:   "Too many failed logins. Try again later.",
	},
	"ru": {
		Lang: "ru", Username: "Имя пользователя", Password: "Пароль", Code: "Код подтверждения", SignIn: "Войти",
		Intro: "Войдите, чтобы управлять серверами.", Theme: "Сменить тему",
		Error:     "Неверное имя пользователя или пароль.",
		ErrorCode: "Неверное имя пользователя, пароль или код подтверждения.",
		TooMany:   "Слишком много неудачных попыток входа. Попробуйте позже.",
	},
	"fr": {
		Lang: "fr", Username: "Nom d'utilisateur", Password: "Mot de passe", Code: "Code d'authentification", SignIn: "Se connecter",
		Intro: "Connectez-vous pour gérer les serveurs.", Theme: "Changer de thème",
		Error:     "Nom d'utilisateur ou mot de passe incorrect.",
		ErrorCode: "Nom d'utilisateur, mot de passe ou code d'authentification incorrect.",
		TooMany:   "Trop de tentatives de connexion échouées. Réessayez plus tard.",
	},
	"es": {
		Lang: "es", Username: "Usuario", Password: "Contraseña", Code: "Código de autenticación", SignIn: "Iniciar sesión",
		Intro: "Inicia sesión para administrar los servidores.", Theme: "Cambiar tema",
		Error:     "Usuario o contraseña incorrectos.",
		ErrorCode: "Usuario, contraseña o código de autenticación incorrectos.",
		TooMany:   "Demasiados intentos de inicio de sesión fallidos. Inténtalo más tarde.",
	},
	"zh-Hans": {
		Lang: "zh-Hans", Username: "用户名", Password: "密码", Code: "验证码", SignIn: "登录",
		Intro: "登录以管理服务器。", Theme: "切换主题",
		Error:     "用户名或密码不正确。",
		ErrorCode: "用户名、密码或验证码不正确。",
		TooMany:   "登录失败次数过多，请稍后再试。",
	},
	"zh-TW": {
		Lang: "zh-TW", Username: "使用者名稱", Password: "密碼", Code: "驗證碼", SignIn: "登入",
		Intro: "登入以管理伺服器。", Theme: "切換主題",
		Error:     "使用者名稱或密碼不正確。",
		ErrorCode: "使用者名稱、密碼或驗證碼不正確。",
		TooMany:   "登入失敗次數過多，請稍後再試。",
	},
}

// defaultLoginText is what a browser that asks for nothing gets.
var defaultLoginText = loginTexts["en"]

// loginTextFor picks the wording for a request's Accept-Language header. The
// header is a list of tags with optional q-values, most wanted first; the
// highest q that the panel speaks wins, and English is the fallback - the same
// rule the Fyne side follows, so the page and the panel agree.
func loginTextFor(header string) loginText {
	if text, ok := loginTexts[bestTag(header)]; ok {
		return text
	}

	return defaultLoginText
}

// bestTag is that same choice reduced to the tag: the language the panel will
// answer this request in, or "" when it speaks none of them. The rule itself
// lives in internal/i18n, which the panel behind this page reads too - one
// implementation, so the form and the page cannot disagree about which language
// the browser asked for.
func bestTag(header string) string {
	return i18n.BestTag(header)
}
