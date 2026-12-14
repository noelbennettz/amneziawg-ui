package auth

import (
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"

	"amneziawg-web-ui/internal/adminpw"
	"amneziawg-web-ui/internal/audit"
)

// MinSetupPasswordLength is the floor for the password the operator picks on
// the first-run page. Everything else in the panel takes a hash it is given;
// this one value is typed by a person, so it is the one length worth checking.
const MinSetupPasswordLength = 12

// setupText is the wording of the first-run page. It is separate from
// loginText because it is a different job - setting a password, not proving
// one - even though both pages are drawn from the same template.
type setupText struct {
	// Lang is what the page declares in <html lang="...">.
	Lang string
	// Title is the page's heading and the top bar's name.
	Title    string
	Intro    string
	Username string
	Password string
	Repeat   string
	Save     string
	// Expired is what a link that is missing, wrong or past its window is
	// told: where the current one is, and that a restart prints another.
	Expired string
	// BadUser is what a login name that is empty, too long or carrying a
	// colon or a space is told.
	BadUser string
	// TooShort and Mismatch are the two ways a submission fails before the
	// password is stored.
	TooShort string
	Mismatch string
	// TooMany is what a blocked address sees instead of the form.
	TooMany string
}

// setupTexts is every language, keyed the way loginTexts is.
var setupTexts = map[string]setupText{
	"en": {
		Lang:     "en",
		Title:    "First start",
		Intro:    "No admin password is set yet. Choose one here to finish the first run. The link that brought you here works once and expires an hour after it was printed.",
		Username: "Admin username",
		Password: "New password (at least 12 characters)",
		Repeat:   "Repeat the password",
		Save:     "Save password",
		Expired:  "This link is no longer valid. The current one is in the container log - look for \"/setup?token=\" - and restarting the container prints a new one.",
		BadUser:  "Use 1 to 64 characters, with no spaces or colon.",
		TooShort: "Use at least 12 characters.",
		Mismatch: "The two entries do not match.",
		TooMany:  "Too many failed attempts. Try again later.",
	},
	"ru": {
		Lang:     "ru",
		Title:    "Первый запуск",
		Intro:    "Пароль администратора ещё не задан. Задайте его здесь, чтобы завершить первый запуск. Ссылка, по которой вы пришли, действует один раз и истекает через час после вывода.",
		Username: "Имя администратора",
		Password: "Новый пароль (не короче 12 символов)",
		Repeat:   "Повторите пароль",
		Save:     "Сохранить пароль",
		Expired:  "Эта ссылка больше не действует. Актуальная — в журнале контейнера (ищите «/setup?token=»); перезапуск контейнера выводит новую.",
		BadUser:  "От 1 до 64 символов, без пробелов и двоеточия.",
		TooShort: "Используйте не меньше 12 символов.",
		Mismatch: "Введённые пароли не совпадают.",
		TooMany:  "Слишком много неудачных попыток. Попробуйте позже.",
	},
	"fr": {
		Lang:     "fr",
		Title:    "Premier démarrage",
		Intro:    "Aucun mot de passe administrateur n'est défini. Choisissez-en un ici pour terminer le premier démarrage. Le lien qui vous a amené ici ne sert qu'une fois et expire une heure après son affichage.",
		Username: "Nom d'administrateur",
		Password: "Nouveau mot de passe (12 caractères minimum)",
		Repeat:   "Répétez le mot de passe",
		Save:     "Enregistrer le mot de passe",
		Expired:  "Ce lien n'est plus valable. Le lien actuel est dans le journal du conteneur (cherchez « /setup?token= ») ; redémarrer le conteneur en affiche un nouveau.",
		BadUser:  "De 1 à 64 caractères, sans espaces ni deux-points.",
		TooShort: "Utilisez au moins 12 caractères.",
		Mismatch: "Les deux saisies ne correspondent pas.",
		TooMany:  "Trop de tentatives échouées. Réessayez plus tard.",
	},
	"es": {
		Lang:     "es",
		Title:    "Primer arranque",
		Intro:    "Todavía no hay contraseña de administrador. Elige una aquí para terminar el primer arranque. El enlace que te trajo aquí sirve una sola vez y caduca una hora después de mostrarse.",
		Username: "Nombre de administrador",
		Password: "Contraseña nueva (12 caracteres como mínimo)",
		Repeat:   "Repite la contraseña",
		Save:     "Guardar contraseña",
		Expired:  "Este enlace ya no es válido. El actual está en el registro del contenedor (busca «/setup?token=»); reiniciar el contenedor muestra uno nuevo.",
		BadUser:  "De 1 a 64 caracteres, sin espacios ni dos puntos.",
		TooShort: "Usa al menos 12 caracteres.",
		Mismatch: "Las dos entradas no coinciden.",
		TooMany:  "Demasiados intentos fallidos. Inténtalo más tarde.",
	},
	"zh-Hans": {
		Lang:     "zh-Hans",
		Title:    "首次启动",
		Intro:    "尚未设置管理员密码。在这里设置一个以完成首次启动。带你来到这里的链接只能使用一次，并在打印一小时后失效。",
		Username: "管理员用户名",
		Password: "新密码（至少 12 个字符）",
		Repeat:   "再次输入密码",
		Save:     "保存密码",
		Expired:  "这个链接已失效。当前链接在容器日志里（搜索 “/setup?token=”），重启容器会打印新的链接。",
		BadUser:  "请使用 1 到 64 个字符，不能包含空格或冒号。",
		TooShort: "请至少使用 12 个字符。",
		Mismatch: "两次输入不一致。",
		TooMany:  "尝试失败次数过多，请稍后再试。",
	},
	"zh-TW": {
		Lang:     "zh-TW",
		Title:    "首次啟動",
		Intro:    "尚未設定管理員密碼。在這裡設定一個以完成首次啟動。帶你來到這裡的連結只能使用一次，並在印出一小時後失效。",
		Username: "管理員使用者名稱",
		Password: "新密碼（至少 12 個字元）",
		Repeat:   "再次輸入密碼",
		Save:     "儲存密碼",
		Expired:  "這個連結已失效。目前連結在容器日誌裡（搜尋 “/setup?token=”），重新啟動容器會印出新的連結。",
		BadUser:  "請使用 1 到 64 個字元，不能包含空格或冒號。",
		TooShort: "請至少使用 12 個字元。",
		Mismatch: "兩次輸入不一致。",
		TooMany:  "嘗試失敗次數過多，請稍後再試。",
	},
}

// setupTextFor picks the first-run page's wording the way loginTextFor picks
// the login page's: the most wanted language the panel speaks, English
// otherwise.
func setupTextFor(header string) setupText {
	if text, ok := setupTexts[bestTag(header)]; ok {
		return text
	}

	return setupTexts["en"]
}

// showSetup serves the first-run page. A token that does not verify - missing,
// mistyped, from an earlier start, or past its window - is not an error worth
// a 500: the page says where the current one is.
func (a *Auth) showSetup(c fiber.Ctx) error {
	if !a.setupPending() {
		return c.Redirect().To(LoginPath)
	}
	token := c.Query("token")
	if !a.setup.Verify(token) {
		page := a.setupPage(c)
		page.Expired = true
		return a.render(c, fiber.StatusForbidden, page)
	}

	page := a.setupPage(c)
	page.Token, page.CSRF = token, a.csrfToken(c)

	return a.render(c, fiber.StatusOK, page)
}

// submitSetup stores the login name and the password the operator chose. The
// token is checked again here: the form carries it, so the page cannot be posted
// without one, and a token that expires while the form is open stops working.
func (a *Auth) submitSetup(c fiber.Ctx) error {
	if !a.setupPending() {
		return c.Redirect().To(LoginPath)
	}

	// The page is reachable without credentials, so it is the one
	// unauthenticated write in the panel: a wrong token counts against the
	// address exactly like a wrong password does.
	if wait := a.limiter.retryAfter(a.clientIP(c)); wait > 0 {
		c.Set(fiber.HeaderRetryAfter, strconv.Itoa(int(wait.Seconds())+1))
		page := a.setupPage(c)
		page.Problem = page.Setup.TooMany
		return a.render(c, fiber.StatusTooManyRequests, page)
	}
	if !a.formTokenValid(c) {
		a.audit.Record(audit.Event{
			Event:  audit.EventCSRFRejected,
			IP:     a.clientIP(c),
			Method: c.Method(),
			Path:   c.Path(),
			Status: fiber.StatusSeeOther,
		})
		return c.Redirect().To(SetupPath)
	}

	token := c.FormValue("token")
	if !a.setup.Verify(token) {
		a.noteFailure(c)
		page := a.setupPage(c)
		page.Expired = true
		return a.render(c, fiber.StatusForbidden, page)
	}

	page := a.setupPage(c)
	name := strings.TrimSpace(c.FormValue("username"))
	if page.ChooseUser {
		// What was typed comes back with the form: the name is half of the
		// credential being created, and retyping it after a password typo
		// is a wasted step.
		page.UserValue = name
		// The name is this page's to set only when nobody configured one:
		// with WEB_UI_USER in the environment the field is not offered, and
		// what arrives instead is ignored.
		if err := adminpw.ValidateUserName(name); err != nil {
			page.Token, page.CSRF = token, a.csrfToken(c)
			page.Problem = page.Setup.BadUser
			return a.render(c, fiber.StatusBadRequest, page)
		}
	}
	password := c.FormValue("password")
	switch {
	case len(password) < MinSetupPasswordLength:
		page.Token, page.CSRF = token, a.csrfToken(c)
		page.Problem = page.Setup.TooShort
		return a.render(c, fiber.StatusBadRequest, page)
	case password != c.FormValue("confirm"):
		page.Token, page.CSRF = token, a.csrfToken(c)
		page.Problem = page.Setup.Mismatch
		return a.render(c, fiber.StatusBadRequest, page)
	}

	encoded, err := adminpw.HashPassword(password)
	if err != nil {
		return err
	}
	// The name goes first: it is the cheaper write, and a panel whose name is
	// stored but whose hash failed stays on this page, where the token still
	// works and the name is not asked for again.
	if page.ChooseUser {
		if err := a.users.Set(name); err != nil {
			return err
		}
	}
	if err := a.setup.Complete(encoded); err != nil {
		return err
	}
	a.limiter.succeed(a.clientIP(c))
	a.audit.Record(audit.Event{
		Event:  audit.EventSetup,
		User:   a.users.User(),
		IP:     a.clientIP(c),
		Method: c.Method(),
		Path:   c.Path(),
		Status: fiber.StatusSeeOther,
	})
	a.rotateCSRF(c)

	return c.Redirect().To(LoginPath)
}

// setupPage is the first-run page's data in the language of the request. The
// token and the CSRF cookie are the caller's to fill in.
func (a *Auth) setupPage(c fiber.Ctx) pageData {
	text := setupTextFor(c.Get(fiber.HeaderAcceptLanguage))

	return pageData{
		Setup:      &text,
		Text:       loginText{Lang: text.Lang},
		ChooseUser: a.chooseUser(),
	}
}

// chooseUser reports whether this first run has to ask for a login name: a
// deployment that set WEB_UI_USER named it already, and one that did not has
// nobody to take the default on its behalf.
func (a *Auth) chooseUser() bool {
	return a.setupPending() && !a.users.Chosen()
}
