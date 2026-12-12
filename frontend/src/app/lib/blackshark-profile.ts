export function isBlackSharkBRB03Profile(profileId?: string) {
  return profileId === 'builtin.blackshark.brb03.ble.rpm'
    || profileId === 'builtin.blackshark.brb03.usb.rpm';
}
