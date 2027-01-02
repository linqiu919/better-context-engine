import { settingsPath } from '../nav'

// What the server reports about a deployment (see internal/httpapi/setup.go).
export type SetupNote={key:string;level:'fix'|'tip'}
export type SetupStep='usage'|'models'|'signup'|'connect'|'done'
export type SetupView={state:''|'open'|'again'|'later'|'done';step:SetupStep;example_password:boolean;checks:SetupNote[];todos:SetupNote[];model_key:boolean;close_signup:boolean;connected:boolean}
export const SETUP_PATH='/api/v1/admin/setup'

// The words for each note, as i18n keys: title, what to do, and for those the
// console can settle, the button and where it leads.
export const SETUP_NOTES:Record<string,{title:string;text:string;action?:string;path?:string}>={
  memory_store:{title:'Data is kept in memory only',text:'Everything is lost when the server restarts. Set BCE_DATABASE_URL and restart.'},
  example_key:{title:'The encryption key is still the example',text:'Replace BCE_ENCRYPTION_KEY and start with an empty database, before any project is indexed.'},
  public_url:{title:'The public address is not set',text:'Company sign-in and passkeys need it. Set BCE_PUBLIC_URL to the HTTPS address of this site and restart.'},
  smtp:{title:'No mail server is set up',text:'Nobody can sign up by email. Set SMTP_USERNAME and SMTP_PASSWORD and restart.'},
  example_password:{title:'The administrator still has the example password',text:'The example password is public. Change it as soon as possible.',action:'Change password',path:settingsPath('users')},
  linuxdo:{title:'LinuxDo login needs to be set up again',text:'The variable LINUXDO_CLIENT_ID is no longer read. Enter the client in the settings.',action:'Set up',path:settingsPath('login')},
  ace_token:{title:'The shared ACE_TOKEN no longer works',text:'Every user connects with a personal token of their own.',action:'Access tokens',path:settingsPath('tokens')},
  setup:{title:'Finish setting up BCE',text:'Some steps of the setup guide are still open.',action:'Go on'},
  model_key:{title:'The embedding model has no API key',text:'Only keyword search works. Semantic search starts once a key is set.',action:'Set up',path:settingsPath('models')},
  team:{title:'Teams are available',text:'Members share projects, rules and memories. Turn it on under “How BCE is used”.',action:'View',path:settingsPath('general')},
  model_log:{title:'Decide whether to record what is sent to models',text:'It is off after an upgrade. Records help with audits and troubleshooting.',action:'View',path:settingsPath('audit','calls')},
}
