package senders

import "github.com/cgalvisleon/et/envar"

var (
	MSG_PROVIDER_NOT_FOUND     = "the send provider %s does not exist"
	MSG_INFOBIP_CONFIG         = "infobip needs base_url and api_key in the integration data of the sender in the tenant"
	MSG_INFOBIP_STATUS         = "infobip answered %d: %s"
	MSG_WHATSAPP_TYPE          = "the WhatsApp type %s is not supported"
	MSG_WHATSAPP_FROM_REQUIRED = "the WhatsApp number of the sender is required (whatsapp_from in the integration data of the sender in the tenant)"
	MSG_LABSMOBILE_CONFIG      = "labsmobile needs username and api_token in the integration data of the sender in the tenant"
	MSG_LABSMOBILE_STATUS      = "labsmobile answered %d: %s"
	MSG_LABSMOBILE_FAILED      = "labsmobile did not send the SMS (code %s): %s"
	MSG_CHANNEL_NOT_SUPPORTED  = "the provider %s does not send %s"
	MSG_META_CONFIG            = "meta needs access_token and phone_number_id in the integration data of the sender in the tenant"
	MSG_META_STATUS            = "meta answered %d: %s"
	MSG_META_FAILED            = "meta answered %d: %s (code %s)"
	MSG_META_WABA_REQUIRED     = "meta needs waba_id (the WhatsApp Business account) in the integration data of the sender in the tenant to manage templates"
	MSG_META_WEBHOOK_OBJECT    = "the webhook is not of a WhatsApp Business account: %s"
	MSG_META_METADATA_TOO_LONG = "the WhatsApp metadata has %d characters and meta accepts up to %d (biz_opaque_callback_data)"
	MSG_RESEND_CONFIG          = "resend needs api_key in the integration data of the sender in the tenant"
	MSG_RESEND_FROM            = "resend needs the sender of the email (email_from in the integration data of the sender in the tenant, from a domain verified in Resend)"
	MSG_RESEND_STATUS          = "resend answered %d: %s"
	MSG_RESEND_FAILED          = "resend did not send the email (%s): %s"
	MSG_RECEIVER_NOT_FOUND     = "the inbound email provider %s does not exist"
	MSG_IMAP_CONFIG            = "imap needs host, username and password of the mailbox"
	MSG_IMAP_SECURITY          = "the imap security %s is not supported (tls or starttls)"
	MSG_INFOBIP_INBOUND        = "the Infobip notification has no results"
	MSG_META_CALLBACK_REQUIRED = "meta needs the callback URL and the verify token to override the webhook of the WhatsApp Business account"
	MSG_GUPSHUP_CONFIG         = "gupshup needs api_key, app_name and source (the WhatsApp number that sends) in the integration data of the sender in the tenant"
	MSG_GUPSHUP_STATUS         = "gupshup answered %d: %s"
	MSG_GUPSHUP_TEMPLATE_ID    = "the WhatsApp template has no Gupshup id: publish it with the sender or paste its Gupshup id in config.template.provider_id of the template"
	MSG_GUPSHUP_INBOUND        = "the Gupshup notification has no type or payload"
	MSG_GUPSHUP_APP_ID         = "gupshup needs app_id (the id of the app in Gupshup) in the integration data of the sender in the tenant to manage templates"
	MSG_GUPSHUP_TEMPLATE_EDIT  = "the template %s is already in Gupshup (id %s) and Gupshup does not edit it: delete it in the provider and publish it again"
)

/**
* init: Traduce los mensajes según LANG
**/
func init() {
	language := envar.Get("LANG", "en")
	switch language {
	case "es":
		{
			MSG_PROVIDER_NOT_FOUND = "el proveedor de envíos %s no existe"
			MSG_INFOBIP_CONFIG = "infobip necesita base_url y api_key en los datos de integración del sender en el tenant"
			MSG_INFOBIP_STATUS = "infobip respondió %d: %s"
			MSG_WHATSAPP_TYPE = "el tipo de WhatsApp %s no está soportado"
			MSG_WHATSAPP_FROM_REQUIRED = "falta el número de WhatsApp del sender (whatsapp_from en los datos de integración del sender en el tenant)"
			MSG_LABSMOBILE_CONFIG = "labsmobile necesita username y api_token en los datos de integración del sender en el tenant"
			MSG_LABSMOBILE_STATUS = "labsmobile respondió %d: %s"
			MSG_LABSMOBILE_FAILED = "labsmobile no envió el SMS (código %s): %s"
			MSG_CHANNEL_NOT_SUPPORTED = "el proveedor %s no envía %s"
			MSG_META_CONFIG = "meta necesita access_token y phone_number_id en los datos de integración del sender en el tenant"
			MSG_META_STATUS = "meta respondió %d: %s"
			MSG_META_FAILED = "meta respondió %d: %s (código %s)"
			MSG_META_WABA_REQUIRED = "meta necesita waba_id (la cuenta de WhatsApp Business) en los datos de integración del sender en el tenant para manejar plantillas"
			MSG_META_WEBHOOK_OBJECT = "el webhook no es de una cuenta de WhatsApp Business: %s"
			MSG_META_METADATA_TOO_LONG = "la metadata del WhatsApp tiene %d caracteres y meta acepta hasta %d (biz_opaque_callback_data)"
			MSG_RESEND_CONFIG = "resend necesita api_key en los datos de integración del sender en el tenant"
			MSG_RESEND_FROM = "resend necesita el remitente del correo (email_from en los datos de integración del sender en el tenant, de un dominio verificado en Resend)"
			MSG_RESEND_STATUS = "resend respondió %d: %s"
			MSG_RESEND_FAILED = "resend no envió el correo (%s): %s"
			MSG_RECEIVER_NOT_FOUND = "el proveedor de correo entrante %s no existe"
			MSG_IMAP_CONFIG = "imap necesita host, usuario y contraseña del buzón"
			MSG_IMAP_SECURITY = "la seguridad imap %s no está soportada (tls o starttls)"
			MSG_INFOBIP_INBOUND = "el aviso de Infobip no trae resultados"
			MSG_META_CALLBACK_REQUIRED = "meta necesita la URL del callback y el verify token para fijar el webhook de la cuenta de WhatsApp Business"
			MSG_GUPSHUP_CONFIG = "gupshup necesita api_key, app_name y source (el número de WhatsApp que envía) en los datos de integración del sender en el tenant"
			MSG_GUPSHUP_STATUS = "gupshup respondió %d: %s"
			MSG_GUPSHUP_TEMPLATE_ID = "la plantilla de WhatsApp no tiene el id de Gupshup: publícala con el sender o pega su id de Gupshup en config.template.provider_id de la plantilla"
			MSG_GUPSHUP_INBOUND = "el aviso de Gupshup no trae type o payload"
			MSG_GUPSHUP_APP_ID = "gupshup necesita app_id (el id de la app en Gupshup) en los datos de integración del sender en el tenant para manejar plantillas"
			MSG_GUPSHUP_TEMPLATE_EDIT = "la plantilla %s ya está en Gupshup (id %s) y Gupshup no la edita: bórrala en el proveedor y publícala de nuevo"
		}
	}
}
