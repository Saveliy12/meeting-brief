const $ = selector => document.querySelector(selector)
const transcript = $('#transcript')
const tasks = $('#tasks')
const wire = $('#wire')
const mobile = matchMedia('(max-width:740px)')
const empty = 'Конкретных задач не зафиксировано.'

function element(tag, value = '', className = '') {
  const node = document.createElement(tag)
  node.className = className
  node.textContent = value
  return node
}

// Work in string offsets of the exact snapshot sent to the server.
function highlight(source, quote) {
  const start = quote ? source.indexOf(quote) : -1
  const end = start + (quote?.length || 0)
  const fragment = document.createDocumentFragment()
  let offset = 0
  for (const part of source.split(/(\n+)/)) {
    if (!part) continue
    const next = offset + part.length
    if (part.startsWith('\n')) {
      fragment.append(element('span', part, 'break'))
      offset = next
      continue
    }
    const line = element('p')
    const selected = start >= 0 && offset < end && next > start
    const before = selected ? source.slice(offset, Math.max(offset, start)) : part
    const speaker = before.match(/^[\p{L} .-]{1,45}:/u)?.[0]
    if (speaker) line.append(element('strong', speaker))
    line.append(before.slice(speaker?.length || 0))
    if (selected) {
      line.className = 'selected'
      line.append(element('mark', source.slice(Math.max(start, offset), Math.min(end, next))))
      if (end < next) line.append(source.slice(end, next))
    }
    fragment.append(line)
    offset = next
  }
  transcript.replaceChildren(fragment)
  const mark = transcript.querySelector('mark')
  if (mark && !mobile.matches) {
    transcript.scrollTop += mark.getBoundingClientRect().top - transcript.getBoundingClientRect().top - transcript.clientHeight / 2
  }
}

function connect() {
  wire.style.visibility = 'hidden'
  const mark = transcript.querySelector('mark')
  const active = tasks.querySelector('[aria-pressed=true]')
  if (!mark || !active || mobile.matches) return
  const box = wire.getBoundingClientRect()
  const pane = transcript.getBoundingClientRect()
  const target = active.getBoundingClientRect()
  const rect = mark.getClientRects()[0]
  if (!rect || rect.top < pane.top || rect.bottom > pane.bottom) return
  const x = pane.right - box.left
  const y = rect.top + rect.height / 2 - box.top
  const X = target.left - box.left
  const Y = target.top + target.height / 2 - box.top
  if (Math.min(y,Y) + box.top < 0 || Math.max(y,Y) + box.top > innerHeight) return
  const mid = (x + X) / 2
  wire.firstElementChild.setAttribute('d', ['M',x,y,'C',mid,y,mid,Y,X,Y].join(' '))
  wire.querySelectorAll('circle').forEach((dot,i) => {
    dot.setAttribute('cx', i ? X : x)
    dot.setAttribute('cy', i ? Y : y)
  })
  wire.style.visibility = 'visible'
}
new ResizeObserver(connect).observe($('.grid'))
window.addEventListener('scroll', connect, {passive:true})
transcript.onscroll = connect
window.addEventListener('resize', connect)

// Use the original utterance, never infer a speaker from the task assignee.
function quoteWithContext(source, quote) {
  const block = element('blockquote')
  const start = source.indexOf(quote)
  if (start < 0) return block
  const end = start + quote.length
  const before = source.slice(0, start).split('\n').pop()
  const after = source.slice(end).split('\n', 1)[0]
  const speaker = before.match(/^[\p{L} .-]{1,45}:/u)?.[0] || ''
  const prefix = Array.from(before.slice(speaker.length))
  const suffix = Array.from(after)
  if (speaker) block.append(element('strong', speaker))
  block.append(
    prefix.length > 120 ? ' …' + prefix.slice(-120).join('') : prefix.join(''),
    element('mark', quote),
    suffix.length > 120 ? suffix.slice(0, 120).join('') + '…' : after
  )
  return block
}

function select(row, source, quote) {
  tasks.querySelector('blockquote')?.remove()
  for (const button of tasks.querySelectorAll('button')) {
    button.setAttribute('aria-pressed', String(row === button))
  }
  const excerpt = quoteWithContext(source, quote)
  row.after(excerpt)
  highlight(source, quote)
  connect()
  if (mobile.matches && document.activeElement === row) {
    excerpt.scrollIntoView({block:'nearest'})
  }
}

export function clearResult() {
  transcript.replaceChildren()
  tasks.replaceChildren()
  $('#summary').replaceChildren()
  wire.style.visibility = 'hidden'
}

export function renderResult(source, result) {
  clearResult()
  const lines = ['Резюме встречи', ...result.summary, '', 'Задачи']
  for (const item of result.summary) $('#summary').append(element('p', item))
  $('#total').textContent = result.tasks.length || ''
  if (!result.tasks.length) {
    tasks.append(element('p', empty))
    lines.push(empty)
  }
  let first
  result.tasks.forEach(({title, assignee, due, evidence}, i) => {
    const meta = [assignee, due].filter(Boolean).join(' · ')
    lines.push('• ' + [title, meta].filter(Boolean).join(' — '))
    const row = element(evidence ? 'button' : 'div', '', 'task')
    const body = element('span', title)
    if (meta) body.append(element('span', meta, 'meta'))
    row.append(element('small', String(i+1).padStart(2,'0')), body)
    if (evidence) {
      row.onclick = () => select(row, source, evidence)
      first ??= row
      const icon = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
      icon.setAttribute('viewBox','0 0 24 24')
      icon.setAttribute('aria-hidden','true')
      const path = document.createElementNS(icon.namespaceURI,'path')
      path.setAttribute('d','M9 15l6-6M10 7l2-2a5 5 0 0 1 7 7l-2 2M14 17l-2 2a5 5 0 0 1-7-7l2-2')
      icon.append(path)
      row.append(icon)
    } else {
      body.append(element('span','Цитата недоступна','meta'))
    }
    tasks.append(row)
  })
  $('#hint').hidden = !first
  if (first) first.click()
  else highlight(source, null)
  return lines.join('\n')
}
