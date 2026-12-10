// Touch ID before saved credentials are used. The switch is kept by the main process, and changing it shows the system prompt at once, so it is not part of the settings' save button
{
  let container = $('div#biometricUnlockContainer'),
    checkbox = $('input#biometricUnlock[type="checkbox"]')

  let showBiometricStatus = (status) => {
    // Kept visible while the check is on, even where it can no longer run, so it can still be turned off
    container.toggle(status != null && (status.available == true || status.enabled == true))

    checkbox.prop('checked', status != null && status.enabled == true)
  }

  // Called when the settings dialog is opened
  var loadBiometricSettings = () => {
    IPCRenderer.invoke('settings:biometric:get').then(showBiometricStatus).catch((e) => {
      showBiometricStatus(null)

      try {
        errorLog(e, 'settings')
      } catch (e) {}
    })
  }

  checkbox.on('change', function() {
    let wanted = $(this).prop('checked')

    checkbox.prop('disabled', true)

    IPCRenderer.invoke('settings:biometric:set', {
      enabled: wanted
    }).then((result) => {
      showBiometricStatus(result)

      if (result.ok)
        return

      // A cancelled prompt needs no message
      if (result.reason == 'canceled')
        return

      showToast(I18next.capitalize(I18next.t('touch ID')), `${I18next.capitalizeFirstLetter(I18next.t(result.reason == 'failed' ? 'the check did not pass; the setting has not been changed' : 'the setting could not be changed; see the log for the cause'))}.`, 'failure')
    }).catch((e) => {
      checkbox.prop('checked', !wanted)

      try {
        errorLog(e, 'settings')
      } catch (e) {}
    }).finally(() => checkbox.prop('disabled', false))
  })
}
