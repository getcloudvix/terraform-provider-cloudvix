# Set the key in the environment instead of the file: export CLOUDVIX_API_KEY=cvx_...
provider "cloudvix" {
  # Refuse any server that costs more than this per hour (euros).
  max_hourly_price = "0.05"
}
