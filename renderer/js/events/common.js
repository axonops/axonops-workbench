{
  let commonPath = Path.join(__dirname, '..', 'js', 'events', 'common')

  loadScript(Path.join(commonPath, 'navigation.js'))
  loadScript(Path.join(commonPath, 'settings.js'))
  loadScript(Path.join(commonPath, 'ai-settings.js'))
  loadScript(Path.join(commonPath, 'biometric-settings.js'))
}
