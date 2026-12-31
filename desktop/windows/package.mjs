// Prepare a Windows x64 runtime, keeping the UI, account and execution tools off disk.
import { copyFileSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { createHash } from 'node:crypto'
import { execFileSync } from 'node:child_process'
import { join, resolve } from 'node:path'
import { NtExecutable, NtExecutableResource, Resource, Data } from 'resedit'

const source = resolve(import.meta.dirname, '../..')
const target = resolve(source, 'desktop/.local/windows')
const directory = join(target, 'application')
const version = '1.0.2'
const runtime = resolve(process.argv[2])
const checksum = createHash('sha256').update(readFileSync(runtime)).digest('hex')
if (checksum !== 'eee30dc8fa1f5ea95490e59f44e46ea68dd24c6e93d22facf70fe5c2d4c2665c')
  throw Error('Expected Electron 44.7.0 win32 x64')
rmSync(directory, { recursive: true, force: true })
mkdirSync(directory, { recursive: true })
execFileSync('tar.exe', ['-xf', runtime, '-C', directory])
const app = join(directory, 'resources/app')
const copy = name => copyFileSync(join(source, name), join(app, name))
for (const path of ['desktop', 'web/src', 'web/public']) mkdirSync(join(app, path), { recursive: true })
for (const name of ['personal.cjs', 'preload.cjs', 'policy.cjs', 'shell.cjs', 'lan.cjs',
  'setup.cjs', 'setup.js', 'setup.html', 'setup.css', 'offline.cjs', 'offline.css',
  'browser-login.cjs', 'browser-login.html']) copy('desktop/' + name)
copy('web/src/tokens.css')
copy('web/public/kite.svg')
copy('LICENSE')
writeFileSync(join(app, 'package.json'), JSON.stringify({
  name: 'kitestring', productName: '纸鸢', version, main: 'desktop/personal.cjs',
}))
rmSync(join(directory, 'resources/default_app.asar'))
const original = join(directory, 'electron.exe')
const exe = NtExecutable.from(readFileSync(original), { ignoreCert: true })
if (exe.newHeader.fileHeader.machine !== 0x8664) throw Error('Not an x64 runtime')
const resources = NtExecutableResource.from(exe)
const icons = Data.IconFile.from(readFileSync(join(import.meta.dirname, 'kite.ico')))
for (const { id, lang } of Resource.IconGroupEntry.fromEntries(resources.entries)) {
  Resource.IconGroupEntry.replaceIconsForResource(resources.entries, id, lang, icons.icons.map(icon => icon.data))
}
for (const info of Resource.VersionInfo.fromEntries(resources.entries)) {
  info.setProductVersion(version)
  info.setFileVersion(version)
  for (const language of info.getAllLanguagesForStringValues()) {
    info.setStringValues(language, {
      FileDescription: '纸鸢', ProductName: '纸鸢', OriginalFilename: 'Kitestring.exe',
      InternalName: 'Kitestring', CompanyName: 'Kitestring',
    })
  }
  info.outputToResourceEntries(resources.entries)
}
resources.outputResource(exe)
writeFileSync(join(directory, 'Kitestring.exe'), Buffer.from(exe.generate()))
rmSync(original)
writeFileSync(join(target, 'version.txt'), version)
