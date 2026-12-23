import {renderResult, clearResult} from './result.js'

const $ = selector => document.querySelector(selector)
const example = "Ирина: Первую версию выпускаем в пятницу. Давайте сверим, что осталось перед запуском.\n\nАня: По дизайну всё согласовано. Я подготовлю финальный макет к среде.\n\nБорис: Я проверю форму регистрации. На мобильных пока есть вопросы.\n\nИрина: Отлично. Письмо для клиентов я отправлю в четверг. Встречаемся после релиза."
const form = $('form')
const text = $('#text')
const submit = $('#submit')
const limit = 50000
let busy = false
let clipboardText = ''
let timer

function theme(dark) {
  document.documentElement.classList.toggle('dark', dark)
  $('#theme').ariaLabel = dark ? 'Включить светлую тему' : 'Включить тёмную тему'
}

const system = matchMedia('(prefers-color-scheme: dark)')
let preference
try { preference = localStorage.getItem('theme') } catch {}
theme(preference ? preference === 'dark' : system.matches)
system.onchange = () => { if (!preference) theme(system.matches) }
$('#theme').onclick = () => {
  const dark = !document.documentElement.classList.contains('dark')
  theme(dark)
  preference = dark ? 'dark' : 'light'
  try { localStorage.setItem('theme', preference) } catch {}
}

function snapshot() {
  return text.value.replace(/^[\p{White_Space}\uFEFF]+|[\p{White_Space}\uFEFF]+$/gu, '')
}

function updateInput() {
  const length = Array.from(snapshot()).length
  $('#counter').textContent = length.toLocaleString('ru-RU') + ' / 50 000'
  $('#counter').classList.toggle('over', length > limit)
  $('#example').hidden = length > 0
  $('#error').textContent = ''
  text.removeAttribute('aria-invalid')
  $('#submit span').textContent = 'Разобрать встречу'
}
text.oninput = updateInput
updateInput()
$('#example').onclick = () => {
  if (snapshot()) return
  text.value += example
  updateInput()
  text.focus()
}
text.onkeydown = event => {
  if ((event.ctrlKey || event.metaKey) && event.key === 'Enter' && !event.isComposing) {
    event.preventDefault()
    if (!busy) form.requestSubmit()
  }
}
if (/Mac/.test(navigator.platform)) $('kbd').textContent = '⌘ ↵'

async function analyze(source) {
  const controller = new AbortController()
  const timeout = setTimeout(() => controller.abort(), 90000)
  try {
    const response = await fetch('/api/analyze', {
      method: 'POST',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({text: source}),
      signal: controller.signal
    })
    const data = await response.json()
    if (!response.ok) return {error: data?.error?.message || 'Сервис временно недоступен.'}
    if (!Array.isArray(data?.summary) || !data.summary.length || !Array.isArray(data.tasks)) {
      throw new SyntaxError()
    }
    return data
  } catch (error) {
    if (controller.signal.aborted) return {error: 'Время ожидания истекло. Попробуйте ещё раз.'}
    if (error instanceof SyntaxError) return {error: 'Не удалось прочитать ответ сервера. Попробуйте ещё раз.'}
    return {error: 'Нет связи с сервером. Проверьте подключение и повторите запрос.'}
  } finally {
    clearTimeout(timeout)
  }
}

form.onsubmit = async event => {
  event.preventDefault()
  if (busy) return
  const source = snapshot()
  if (!source || Array.from(source).length > limit) {
    $('#error').textContent = source ? 'Сократите текст до 50 000 символов.' : 'Введите текст встречи.'
    text.setAttribute('aria-invalid', 'true')
    text.focus()
    return
  }
  $('#error').textContent = ''
  busy = submit.disabled = text.readOnly = true
  $('#submit span').textContent = 'Разбираем встречу…'
  $('kbd').hidden = true
  const data = await analyze(source)
  busy = submit.disabled = text.readOnly = false
  $('kbd').hidden = false
  if (data.error) {
    $('#error').textContent = data.error
    $('#submit span').textContent = 'Повторить'
    submit.focus()
    return
  }
  history.pushState({view: 'result'}, '')
  form.hidden = true
  $('#result').hidden = $('#reset').hidden = false
  clipboardText = renderResult(source, data)
  $('#result h1').focus({preventScroll:true})
  window.scrollTo(0, 0)
}

$('#back').onclick = () => history.back()
$('#reset').onclick = () => {
  text.value = ''
  history.back()
}

// Keep the transcript in the form, never in browser history.
window.addEventListener('popstate', () => {
  if (!form.hidden) return
  clearResult()
  clipboardText = $('#manual').value = $('#status').textContent = ''
  $('#manual').hidden = $('#result').hidden = $('#reset').hidden = true
  form.hidden = false
  updateInput()
  text.focus({preventScroll:true})
  window.scrollTo(0, 0)
})

$('#copy').onclick = async () => {
  clearTimeout(timer)
  try {
    await navigator.clipboard.writeText(clipboardText)
    $('#manual').hidden = true
    $('#status').textContent = 'Скопировано'
  } catch {
    if (!clipboardText) return
    $('#manual').hidden = false
    $('#manual').value = clipboardText
    $('#manual').select()
    $('#status').textContent = 'Скопируйте выделенный текст вручную'
  }
  timer = setTimeout(() => { $('#status').textContent = '' }, 3000)
}
