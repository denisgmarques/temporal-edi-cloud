variable "instance_type" {
  description = "Type of the single EC2 instance. c7i-flex.large (4 GiB) is the fallback if 2 GiB is not enough."
  type        = string
  default     = "t3.small"

  validation {
    condition     = contains(["t3.small", "c7i-flex.large"], var.instance_type)
    error_message = "The instance_type must be t3.small or c7i-flex.large."
  }
}

# --- timers -------------------------------------------------------------------
# Changing one of them replaces the instance on the next `make up`.

variable "retailer_response_deadline_seconds" {
  description = "How long the retailer waits for the 855 before it cancels the order."
  type        = number
  default     = 600

  validation {
    condition     = var.retailer_response_deadline_seconds > 0 && floor(var.retailer_response_deadline_seconds) == var.retailer_response_deadline_seconds
    error_message = "The retailer_response_deadline_seconds must be a positive whole number."
  }
}

variable "retailer_reminder_after_seconds" {
  description = "When the retailer raises a reminder alert for an unanswered order."
  type        = number
  default     = 300

  validation {
    condition     = var.retailer_reminder_after_seconds > 0 && floor(var.retailer_reminder_after_seconds) == var.retailer_reminder_after_seconds
    error_message = "The retailer_reminder_after_seconds must be a positive whole number."
  }

  validation {
    condition     = var.retailer_reminder_after_seconds < var.retailer_response_deadline_seconds
    error_message = "The reminder must come before the retailer response deadline."
  }
}

variable "supplier_decision_deadline_seconds" {
  description = "How long the supplier waits for a panel decision before it rejects the order."
  type        = number
  default     = 480

  validation {
    condition     = var.supplier_decision_deadline_seconds > 0 && floor(var.supplier_decision_deadline_seconds) == var.supplier_decision_deadline_seconds
    error_message = "The supplier_decision_deadline_seconds must be a positive whole number."
  }
}

variable "panel_refresh_seconds" {
  description = "How often the panel page refreshes its timeline."
  type        = number
  default     = 3

  validation {
    condition     = var.panel_refresh_seconds > 0 && floor(var.panel_refresh_seconds) == var.panel_refresh_seconds
    error_message = "The panel_refresh_seconds must be a positive whole number."
  }
}
