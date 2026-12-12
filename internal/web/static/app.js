const app = document.querySelector("#app");
const notice = document.querySelector("#notice");
const syncButton = document.querySelector("#sync");
const describeButton = document.querySelector("#describe");
let loaded = [];
let total = 0;

function showNotice(text) {
  if (!text) {
    notice.hidden = true;
    notice.textContent = "";
    return;
  }
  notice.hidden = false;
  notice.textContent = text;
}

async function api(path, options) {
  const response = await fetch(path, options);
  const data = await response.json().catch(() => ({}));
  if (!response.ok) {
    const error = new Error(data.error || response.statusText);
    error.payload = data;
    throw error;
  }
  return data;
}

function route() {
  const hash = location.hash || "#/";
  document.querySelector("#tab-feed").classList.toggle("active", !hash.startsWith("#/status"));
  document.querySelector("#tab-status").classList.toggle("active", hash.startsWith("#/status"));
  if (hash.startsWith("#/status")) return renderStatus();
  return renderFeed(true);
}

function esc(text) {
  return String(text ?? "").replace(/[&<>"']/g, (ch) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
  }[ch]));
}

function linkify(text) {
  return esc(text).replace(/https?:\/\/[^\s<]+/g, (url) => `<a href="${url}" target="_blank" rel="noopener noreferrer">${url}</a>`);
}

function importBar() {
  return `<form id="import" class="import">
    <input id="zip" name="file" type="file" accept=".zip,application/zip">
    <input id="dir" name="files" type="file" webkitdirectory multiple>
    <button type="submit">Импорт</button>
  </form>`;
}

function attachmentHTML(att) {
  if (att.media_id) {
    const alt = esc(att.description || att.file_name || att.kind || "изображение");
    const caption = att.description ? `<p class="caption">${esc(att.description)}</p>` : "";
    return `<img src="/api/media/${att.media_id}" alt="${alt}">${caption}`;
  }
  if (att.absent) {
    const name = att.file_name ? ` ${esc(att.file_name)}` : "";
    return `<p class="absent">Вложение отсутствует: ${esc(att.kind || "файл")}${name}</p>`;
  }
  if (att.kind || att.file_name) {
    return `<p class="muted">${esc(att.kind || "файл")}${att.file_name ? " · " + esc(att.file_name) : ""}</p>`;
  }
  return "";
}

function cards(messages) {
  const groups = [];
  for (const item of messages) {
    const prev = groups[groups.length - 1];
    if (item.grouped_id && prev && prev.grouped_id === item.grouped_id) {
      prev.items.push(item);
      continue;
    }
    groups.push({ grouped_id: item.grouped_id || "", items: [item] });
  }
  return groups.map((group) => {
    const head = group.items[0];
    if (head.kind === "service") {
      const who = head.author_name ? esc(head.author_name) + " · " : "";
      return `<article class="card"><p class="muted">${esc(head.date)} · ${who}${esc(head.service_action || "служебное")}</p></article>`;
    }
    const authors = [...new Set(group.items.map((item) => item.author_name).filter(Boolean))].map(esc).join(", ");
    const text = group.items.map((item) => item.text).filter(Boolean).join("\n\n");
    const reply = group.items.find((item) => item.reply_to_message_id);
    const photos = group.items.flatMap((item) => item.attachments || []).map(attachmentHTML).join("");
    return `<article class="card">
      <div class="meta">${esc(head.date)}${authors ? " · " + authors : ""} · #${head.message_id}</div>
      ${reply ? `<p class="muted">ответ на #${reply.reply_to_message_id}</p>` : ""}
      ${text ? `<p class="full">${linkify(text)}</p>` : ""}
      ${photos ? `<div class="photos">${photos}</div>` : ""}
    </article>`;
  }).join("");
}

async function renderFeed(reset) {
  if (reset) loaded = [];
  app.innerHTML = `${importBar()}<div id="feed" class="muted">Загрузка…</div>`;
  bindImport();
  try {
    const data = await api(`/api/messages?limit=100&offset=${loaded.length}`);
    total = data.total || 0;
    loaded = loaded.concat(data.messages || []);
    paint();
  } catch (error) {
    document.querySelector("#feed").textContent = error.message;
  }
}

function paint() {
  const host = document.querySelector("#feed");
  if (!host) return;
  if (!loaded.length) {
    host.className = "empty";
    host.textContent = "Пока пусто. Импортируйте экспорт Telegram Desktop (zip или каталог с result.json) или синхронизируйте чат.";
    return;
  }
  host.className = "";
  const more = loaded.length < total
    ? `<button id="more" class="ghost" type="button">Дальше</button>`
    : "";
  host.innerHTML = cards(loaded) + more;
  const button = document.querySelector("#more");
  if (button) button.addEventListener("click", () => renderFeed(false));
}

function bindImport() {
  const form = document.querySelector("#import");
  if (!form) return;
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    const zip = document.querySelector("#zip");
    const dir = document.querySelector("#dir");
    const body = new FormData();
    if (zip.files.length) {
      body.append("file", zip.files[0], zip.files[0].name);
    } else if (dir.files.length) {
      for (const file of dir.files) {
        body.append("files", file, file.webkitRelativePath || file.name);
      }
    } else {
      showNotice("Выберите zip или каталог экспорта.");
      return;
    }
    form.querySelector("button").disabled = true;
    showNotice("Импорт…");
    try {
      const report = await api("/api/import", { method: "POST", body });
      const described = report.described ? `, описаний ${report.described}` : "";
      const failed = report.describe_failed ? `, без описания ${report.describe_failed}` : "";
      showNotice(`Импорт: новых ${report.added}, изображений ${report.attached}, без файла ${report.absent}${described}${failed}.`);
      renderFeed(true);
    } catch (error) {
      showNotice(error.message);
      form.querySelector("button").disabled = false;
    }
  });
}

async function renderStatus() {
  app.innerHTML = `<p class="muted">Загрузка…</p>`;
  try {
    const status = await api("/api/status");
    const run = status.last_run
      ? `${esc(status.last_run.status)} · просмотрено ${status.last_run.found}, новых ${status.last_run.added}
         <div class="muted">${esc(status.last_run.started_at)}${status.last_run.error ? " · " + esc(status.last_run.error) : ""}</div>`
      : "ещё не было";
    const session = status.session_ok ? "сессия отмечалась как авторизованная" : "сессия ещё не подтверждена входом или синхронизацией";
    const boundary = status.checkpoint.history_complete
      ? `история дочитана, граница сообщения ${status.checkpoint.message_id || 0}`
      : "успешной полной синхронизации ещё не было";
    app.innerHTML = `
      <section class="panel">
        <h2>Архив</h2>
        <p>сообщений ${status.counts.messages} · файлов изображений ${status.counts.media} · без файла ${status.counts.absent}</p>
        <p class="muted">${status.vision_enabled ? "Модель для описаний картинок настроена." : "Модель для описаний не настроена: лента работает без описаний."}</p>
        <p class="muted">${esc(session)}. Файл сессии: ${status.session_file ? "есть" : "нет"}.</p>
      </section>
      <section class="panel">
        <h2>Последний запуск</h2>
        <p>${run}</p>
        <p class="muted">${esc(boundary)}</p>
      </section>
      <section class="panel">
        <h2>Расписание</h2>
        <p>${String(status.schedule.hour).padStart(2, "0")}:${String(status.schedule.minute).padStart(2, "0")} ${esc(status.schedule.timezone)}</p>
        <p class="muted">${status.schedule.due ? "Время запуска сегодня уже было, успешная синхронизация ещё не отмечена." : "Либо время ещё не наступило, либо сегодняшний запуск уже успешен."} Следующая отметка: ${esc(status.schedule.next_at)}</p>
        <p class="muted">Поставьте страницу на экран из меню браузера: «Добавить на главный экран». Открывайте её только с этого телефона, пока serve запущен.</p>
      </section>`;
  } catch (error) {
    app.innerHTML = `<p>${esc(error.message)}</p>`;
  }
}

function lockActions(locked) {
  syncButton.disabled = locked;
  describeButton.disabled = locked;
}

syncButton.addEventListener("click", async () => {
  lockActions(true);
  showNotice("Синхронизация…");
  try {
    const data = await api("/api/sync", { method: "POST" });
    showNotice(`Готово: просмотрено ${data.examined ?? 0}, новых ${data.added ?? 0}, изображений ${data.attached ?? 0}.`);
  } catch (error) {
    showNotice(error.message);
  } finally {
    lockActions(false);
    route();
  }
});

describeButton.addEventListener("click", async () => {
  lockActions(true);
  showNotice("Описание картинок…");
  try {
    const data = await api("/api/describe", { method: "POST" });
    if (!data.enabled) {
      const pending = data.missing ? ` Без описания: ${data.missing}.` : "";
      showNotice("Модель не настроена: описания не запрашивались." + pending);
    } else {
      showNotice(`Описано ${data.described ?? 0}, не удалось ${data.failed ?? 0}.`);
    }
  } catch (error) {
    showNotice(error.message);
  } finally {
    lockActions(false);
    route();
  }
});

window.addEventListener("hashchange", route);
if ("serviceWorker" in navigator) {
  navigator.serviceWorker.register("/sw.js").catch(() => {});
}
route();
