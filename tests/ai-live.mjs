// Real browser -> Desktop bridge -> SQLite/sync -> disposable server/worker.
// The external model is the server fixture; no application routes are mocked.
import {chromium,expect} from '../../frontend/node_modules/@playwright/test/index.mjs'
import {existsSync} from 'node:fs'

const {GEMSNOTE_AI_DESKTOP_BASE:base,GEMSNOTE_AI_DESKTOP_LOCAL_NOTE:localId,GEMSNOTE_AI_DESKTOP_REMOTE_NOTE:remoteId,GEMSNOTE_AI_DESKTOP_SERVER:server,GEMSNOTE_AI_DESKTOP_TOKEN:token}=process.env
if(process.env.GEMSNOTE_AI_E2E!=='1'||!base||!server||[base,server].some(value=>new URL(value).hostname!=='127.0.0.1')||![localId,remoteId].every(id=>/^[a-f\d]{24}$/.test(id||''))||!token)throw new Error('Requires an isolated live Desktop fixture')
const executablePath=['/usr/bin/chromium','/usr/bin/google-chrome'].find(existsSync)
const browser=await chromium.launch({headless:true,...(executablePath?{executablePath}:{})})
try{
 const page=await browser.newPage({viewport:{width:1400,height:1000}}),errors=[]
 page.on('pageerror',error=>errors.push(error.message))
 page.on('request',request=>{const url=new URL(request.url());if(url.pathname.startsWith('/api2/ai/')){expect(url.searchParams.has('token')).toBe(false);expect(request.headers().authorization).toBeUndefined()}})
 page.on('response',response=>{const url=new URL(response.url());if(url.pathname.startsWith('/api2/')&&response.status()>=400)errors.push(`HTTP ${response.status()} ${url.pathname}`)})
 await page.addInitScript(()=>{localStorage.setItem('gemsnote:language','zh-CN');sessionStorage.removeItem('gemsnote:api2-token')})
 async function document(origin,id,credential=''){const response=await fetch(`${origin}/api2/document`,{method:'POST',headers:{'Content-Type':'application/json',...(credential?{Authorization:`Bearer ${credential}`}:{})},body:JSON.stringify({noteId:id})});expect(response.status).toBe(200);return response.json()}
 await page.goto(`${base}/note/${localId}`)
 await expect(page.getByRole('textbox',{name:'笔记标题',exact:true})).toHaveValue('AI HTTP title')
 await page.getByRole('button',{name:'编辑',exact:true}).click()
 await page.getByRole('textbox',{name:'Markdown 正文',exact:true}).fill('# Desktop live browser draft 😀')
 await expect.poll(async()=>(await document(base,localId)).Content).toBe('# Desktop live browser draft 😀')
 expect((await document(server,remoteId,token)).Content).toBe('# AI HTTP body')
 await page.getByRole('button',{name:'AI 助手',exact:true}).click()
 const panel=page.getByRole('region',{name:'AI 助手'})
 const input=panel.getByRole('textbox',{name:'给 AI 的消息'})
 await expect(panel.getByRole('button',{name:'发送',exact:true})).toHaveCount(0)
 await expect(panel.getByText('包含当前笔记正文',{exact:true})).toHaveCount(0)
 await expect(panel.locator('summary')).toHaveCount(0)
 await input.fill('Review the actual Desktop browser draft')
 await input.press('Enter')
 await expect(panel.getByRole('button',{name:'接受并保存',exact:true})).toBeVisible({timeout:30000})
 expect((await document(server,remoteId,token)).Content).toBe('# AI HTTP body')
 expect((await document(base,localId)).Content).toBe('# Desktop live browser draft 😀')
 await panel.getByRole('button',{name:'接受并保存',exact:true}).click()
 await expect(panel.getByText('Harness completed',{exact:true})).toBeVisible({timeout:30000})
 const cached=await document(base,localId)
 expect(cached.Content).toBe('# AI HTTP body');expect(cached.BlockExternalMedia).toBe(true)
 expect((await (await fetch(`${base}/api2/bootstrap`)).json()).PendingChanges).toBe(true)
 const synced=await (await fetch(`${base}/api2/web/sync`,{method:'POST',headers:{'Content-Type':'application/json'},body:'{}'})).json()
 expect(synced.Ok).toBe(true)
 expect((await document(base,localId)).Note.Usn).toBe((await document(server,remoteId,token)).Note.Usn)
 expect(errors).toEqual([])
 console.log('Desktop client harness: new UI, proxy stream, local approval/policy and explicit upload passed')
}finally{await browser.close()}
